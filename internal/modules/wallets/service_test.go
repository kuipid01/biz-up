package wallets

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/platform/email"
)

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	port, _ := strconv.Atoi(defaultEnv("DB_PORT", "5432"))
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(defaultEnv("DB_USER", "postgres"), os.Getenv("DB_PASSWORD")),
		Host:     fmt.Sprintf("%s:%d", defaultEnv("DB_HOST", "localhost"), port),
		Path:     "/" + defaultEnv("DB_NAME", "bizup"),
		RawQuery: "sslmode=disable",
	}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping wallet test: %v", err)
	}
	return db
}

func defaultEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func cleanupWallet(t *testing.T, db *gorm.DB, businessID uuid.UUID) {
	t.Helper()
	db.Exec("DELETE FROM wallet_transactions WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM business_wallets WHERE business_id = ?", businessID)
}

type stubGateway struct {
	payment  *Payment
	fail     bool
	notFound bool
}

func (g *stubGateway) Configured() bool { return true }
func (g *stubGateway) Initialize(context.Context, InitializeRequest) (*InitializeResult, error) {
	return &InitializeResult{AuthorizationURL: "https://checkout.paystack.test/abc", Reference: "ref"}, nil
}
func (g *stubGateway) Verify(context.Context, string) (*Payment, error) {
	if g.notFound {
		return nil, fmt.Errorf("paystack: Transaction reference not found. (HTTP 400): %w", ErrPaymentNotFound)
	}
	if g.fail {
		return nil, errors.New("paystack unavailable")
	}
	return g.payment, nil
}
func (g *stubGateway) VerifySignature([]byte, string) bool { return true }

type captureSender struct {
	messages []email.Message
}

func (s *captureSender) Send(_ context.Context, message email.Message) error {
	s.messages = append(s.messages, message)
	return nil
}

func TestWalletFundingAndLedger(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	t.Cleanup(func() { cleanupWallet(t, db, businessID) })

	repo := NewRepository(db)
	sender := &captureSender{}
	service := NewService(repo, &stubGateway{payment: &Payment{
		Status: "success", Reference: "ignored", Amount: 2000000, Currency: "NGN", ID: 42,
	}}, sender, Config{Currency: "NGN", MinFundingMinor: 1000000, AlertEmail: "ops@biztika.test"}, slog.Default())

	if _, err := service.StartFunding(ctx, businessID, 500000, ""); err == nil {
		t.Fatal("expected funding below the minimum to be rejected")
	}

	funding, err := service.StartFunding(ctx, businessID, 2000000, "owner@example.com")
	if err != nil {
		t.Fatalf("start funding: %v", err)
	}
	if funding.AuthorizationURL == "" || funding.Reference == "" {
		t.Fatalf("unexpected funding: %+v", funding)
	}

	wallet, txn, err := service.VerifyFunding(ctx, businessID, funding.Reference)
	if err != nil {
		t.Fatalf("verify funding: %v", err)
	}
	if wallet.BalanceMinor != 2000000 || txn.Status != TransactionCompleted {
		t.Fatalf("wallet not credited: balance=%d txn=%s", wallet.BalanceMinor, txn.Status)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("expected one ops alert, got %d", len(sender.messages))
	}

	// Verifying again is idempotent and does not alert twice.
	wallet, _, err = service.VerifyFunding(ctx, businessID, funding.Reference)
	if err != nil {
		t.Fatalf("re-verify: %v", err)
	}
	if wallet.BalanceMinor != 2000000 {
		t.Fatalf("funding applied twice: %d", wallet.BalanceMinor)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("funding alert repeated: %d", len(sender.messages))
	}

	// Delivery charges debit the wallet once per reference.
	if _, err := service.ChargeDelivery(ctx, businessID, 500000, "delivery:shipbubble:SB-1", "delivery"); err != nil {
		t.Fatalf("charge delivery: %v", err)
	}
	if _, err := service.ChargeDelivery(ctx, businessID, 500000, "delivery:shipbubble:SB-1", "delivery"); err != nil {
		t.Fatalf("idempotent charge: %v", err)
	}
	balance, _, err := service.Balance(ctx, businessID)
	if err != nil {
		t.Fatalf("balance: %v", err)
	}
	if balance != 1500000 {
		t.Fatalf("expected 1500000 after one charge, got %d", balance)
	}
	if _, err := service.ChargeDelivery(ctx, businessID, 9000000, "delivery:shipbubble:SB-2", "delivery"); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("expected insufficient balance, got %v", err)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("unexpected extra alerts: %d", len(sender.messages))
	}
}

func TestFundingJanitorExpiresUnpaidIntents(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	t.Cleanup(func() { cleanupWallet(t, db, businessID) })

	repo := NewRepository(db)
	// The janitor is global, so close intents left behind by earlier runs (the
	// shared dev database can hold backdated rows) to keep the counts meaningful.
	if err := db.Exec("UPDATE wallet_transactions SET status = ? WHERE kind = ? AND direction = ? AND status = ? AND created_at < now() - interval '1 hour'",
		TransactionExpired, KindFunding, DirectionCredit, TransactionPending).Error; err != nil {
		t.Fatalf("clear stale intents: %v", err)
	}
	gateway := &stubGateway{payment: &Payment{Status: "abandoned", Reference: "stale"}}
	service := NewService(repo, gateway, nil, Config{Currency: "NGN", MinFundingMinor: 1000000, IntentTTL: time.Hour}, slog.Default())

	backdate := func(id uuid.UUID) {
		t.Helper()
		if err := db.Exec("UPDATE wallet_transactions SET created_at = now() - interval '2 days' WHERE id = ?", id).Error; err != nil {
			t.Fatalf("backdate intent: %v", err)
		}
	}
	status := func(reference string) string {
		t.Helper()
		var row Transaction
		if err := db.Where("reference = ?", reference).First(&row).Error; err != nil {
			t.Fatalf("load %s: %v", reference, err)
		}
		return row.Status
	}

	stale, err := repo.CreatePendingFunding(ctx, businessID, "wal_stale", 2000000, "paystack", "Wallet funding")
	if err != nil {
		t.Fatalf("create stale intent: %v", err)
	}
	backdate(stale.ID)
	fresh, err := repo.CreatePendingFunding(ctx, businessID, "wal_fresh", 2000000, "paystack", "Wallet funding")
	if err != nil {
		t.Fatalf("create fresh intent: %v", err)
	}

	result, err := service.ExpireStaleFunding(ctx, time.Now().UTC().Add(-time.Hour), 50)
	if err != nil {
		t.Fatalf("expire stale funding: %v", err)
	}
	if result.Expired != 1 {
		t.Fatalf("expected one expired intent, got %+v", result)
	}
	if got := status("wal_stale"); got != TransactionExpired {
		t.Fatalf("expected the stale intent to expire, got %s", got)
	}
	if got := status("wal_fresh"); got != TransactionPending {
		t.Fatalf("expected the fresh intent to stay pending, got %s", got)
	}
	if balance, _, err := service.Balance(ctx, businessID); err != nil || balance != 0 {
		t.Fatalf("expiring must not move money: balance=%d err=%v", balance, err)
	}
	if fresh.ID == uuid.Nil {
		t.Fatal("fresh intent was not created")
	}

	// A payment that landed after the expiry still credits the wallet.
	gateway.payment = &Payment{Status: "success", Reference: "wal_stale", Amount: 2000000, Currency: "NGN", ID: 99}
	wallet, txn, err := service.VerifyFunding(ctx, businessID, "wal_stale")
	if err != nil {
		t.Fatalf("settle expired intent: %v", err)
	}
	if wallet.BalanceMinor != 2000000 || txn.Status != TransactionCompleted {
		t.Fatalf("late payment not credited: balance=%d status=%s", wallet.BalanceMinor, txn.Status)
	}

	// An intent whose payment state cannot be checked stays pending for a retry.
	unchecked, err := repo.CreatePendingFunding(ctx, businessID, "wal_unchecked", 2000000, "paystack", "Wallet funding")
	if err != nil {
		t.Fatalf("create unchecked intent: %v", err)
	}
	backdate(unchecked.ID)
	gateway.fail = true
	result, err = service.ExpireStaleFunding(ctx, time.Now().UTC().Add(-time.Hour), 50)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if result.Skipped != 1 || result.Expired != 0 {
		t.Fatalf("expected the unverifiable intent to be skipped, got %+v", result)
	}
	if got := status("wal_unchecked"); got != TransactionPending {
		t.Fatalf("expected the unchecked intent to stay pending, got %s", got)
	}

	// A reference the provider has never seen can never be paid: it expires.
	unknown, err := repo.CreatePendingFunding(ctx, businessID, "wal_unknown", 2000000, "paystack", "Wallet funding")
	if err != nil {
		t.Fatalf("create unknown intent: %v", err)
	}
	backdate(unknown.ID)
	gateway.fail = false
	gateway.notFound = true
	result, err = service.ExpireStaleFunding(ctx, time.Now().UTC().Add(-time.Hour), 50)
	if err != nil {
		t.Fatalf("third pass: %v", err)
	}
	if result.Expired != 2 {
		t.Fatalf("expected the unknown reference to expire, got %+v", result)
	}
	if got := status("wal_unknown"); got != TransactionExpired {
		t.Fatalf("expected an unknown reference to expire, got %s", got)
	}
}

func TestPaystackGatewayInitializeVerifyAndSignature(t *testing.T) {
	var sawAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/transaction/initialize":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["amount"].(float64) != 1000000 || body["email"] != "owner@example.com" {
				t.Errorf("unexpected initialize body: %v", body)
			}
			_, _ = w.Write([]byte(`{"status":true,"data":{"authorization_url":"https://checkout.paystack.com/x","access_code":"a","reference":"wal_1"}}`))
		case "/transaction/verify/wal_1":
			_, _ = w.Write([]byte(`{"status":true,"data":{"status":"success","reference":"wal_1","amount":1000000,"currency":"NGN","id":7}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	gateway := NewPaystackGateway("sk_test_secret")
	gateway.base = server.URL

	init, err := gateway.Initialize(context.Background(), InitializeRequest{
		Email: "owner@example.com", AmountMinor: 1000000, Currency: "NGN", Reference: "wal_1",
	})
	if err != nil || init.AuthorizationURL == "" {
		t.Fatalf("initialize: %+v %v", init, err)
	}
	payment, err := gateway.Verify(context.Background(), "wal_1")
	if err != nil || payment.Status != "success" || payment.Amount != 1000000 {
		t.Fatalf("verify: %+v %v", payment, err)
	}
	if sawAuth != "Bearer sk_test_secret" {
		t.Errorf("unexpected auth header %q", sawAuth)
	}

	body := []byte(`{"event":"charge.success"}`)
	mac := hmac.New(sha512.New, []byte("sk_test_secret"))
	mac.Write(body)
	signature := hex.EncodeToString(mac.Sum(nil))
	if !gateway.VerifySignature(body, signature) {
		t.Fatal("expected valid signature")
	}
	if gateway.VerifySignature([]byte(`{"event":"other"}`), signature) {
		t.Fatal("expected tampered payload to fail")
	}
	if NewPaystackGateway("").VerifySignature(body, signature) {
		t.Fatal("unconfigured gateway must not accept signatures")
	}
}

func TestWalletRejectsUnconfiguredPayments(t *testing.T) {
	db := testDB(t)
	businessID := uuid.New()
	t.Cleanup(func() { cleanupWallet(t, db, businessID) })
	service := NewService(NewRepository(db), NewPaystackGateway(""), nil, Config{}, slog.Default())
	if _, err := service.StartFunding(context.Background(), businessID, 2000000, "owner@example.com"); err == nil {
		t.Fatal("expected unconfigured payments to fail")
	}
}
