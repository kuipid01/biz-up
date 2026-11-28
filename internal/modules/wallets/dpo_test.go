package wallets

import (
	"context"
	"encoding/xml"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestDPOGatewayInitializeAndVerify(t *testing.T) {
	var createBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		if strings.Contains(body, "<Request>createToken</Request>") {
			createBody = body
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<API3G><Result>000</Result><ResultExplanation>Success</ResultExplanation><TransToken>tok_123</TransToken></API3G>`))
			return
		}
		if strings.Contains(body, "<Request>verifyToken</Request>") {
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<API3G><Result>000</Result><ResultExplanation>Success</ResultExplanation><TransactionAmount>1250.50</TransactionAmount><TransactionCurrency>ZAR</TransactionCurrency><TransRef>dpo_ref_1</TransRef></API3G>`))
			return
		}
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	defer server.Close()

	gateway := NewDPOGateway("company-token", "12345", server.URL)
	if !gateway.Configured() {
		t.Fatal("gateway should be configured")
	}

	result, err := gateway.Initialize(context.Background(), InitializeRequest{
		Email: "owner@example.com", AmountMinor: 125050, Currency: "ZAR",
		Reference: "wal_zar_1", CallbackURL: "https://app.biztika.test/wallet/callback",
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if !strings.Contains(result.AuthorizationURL, "ID=tok_123") {
		t.Fatalf("unexpected authorization URL %q", result.AuthorizationURL)
	}
	for _, want := range []string{
		"<CompanyToken>company-token</CompanyToken>",
		"<PaymentAmount>1250.50</PaymentAmount>",
		"<PaymentCurrency>ZAR</PaymentCurrency>",
		"<CompanyRef>wal_zar_1</CompanyRef>",
		"<ServiceType>12345</ServiceType>",
	} {
		if !strings.Contains(createBody, want) {
			t.Fatalf("createToken body missing %q:\n%s", want, createBody)
		}
	}

	payment, err := gateway.Verify(context.Background(), "wal_zar_1")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if payment.Status != "success" || payment.Amount != 125050 || payment.Currency != "ZAR" {
		t.Fatalf("unexpected payment: %+v", payment)
	}
	if payment.Reference != "wal_zar_1" || payment.ProviderReference != "dpo_ref_1" {
		t.Fatalf("unexpected references: %+v", payment)
	}
}

func TestDPOGatewayRejectsFailedCreateToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<API3G><Result>900</Result><ResultExplanation>Declined</ResultExplanation></API3G>`))
	}))
	defer server.Close()

	gateway := NewDPOGateway("company-token", "12345", server.URL)
	if _, err := gateway.Initialize(context.Background(), InitializeRequest{
		AmountMinor: 5000, Currency: "TZS", Reference: "wal_tzs_1",
	}); err == nil || !strings.Contains(err.Error(), "Declined") {
		t.Fatalf("expected declined error, got %v", err)
	}
}

func TestMajorAmountUsesCurrencyExponent(t *testing.T) {
	cases := []struct {
		minor    int64
		currency string
		want     string
	}{
		{125050, "ZAR", "1250.50"},
		{5000, "UGX", "5000"},
		{7000, "RWF", "7000"},
		{100500, "KES", "1005.00"},
	}
	for _, tc := range cases {
		if got := majorAmount(tc.minor, tc.currency); got != tc.want {
			t.Fatalf("majorAmount(%d, %s) = %q, want %q", tc.minor, tc.currency, got, tc.want)
		}
		back, err := parseMajorAmount(tc.want, tc.currency)
		if err != nil || back != tc.minor {
			t.Fatalf("parseMajorAmount(%q, %s) = %d, %v", tc.want, tc.currency, back, err)
		}
	}
}

type routerStubGateway struct{ configured bool }

func (g routerStubGateway) Configured() bool { return g.configured }
func (g routerStubGateway) Initialize(context.Context, InitializeRequest) (*InitializeResult, error) {
	return &InitializeResult{}, nil
}
func (g routerStubGateway) Verify(context.Context, string) (*Payment, error) { return &Payment{}, nil }
func (g routerStubGateway) VerifySignature([]byte, string) bool              { return false }

func TestGatewayRouterPicksProviderByCurrency(t *testing.T) {
	router := NewGatewayRouter(routerStubGateway{true}, routerStubGateway{true})
	for _, currency := range []string{"NGN", "GHS", "KES", "ZAR"} {
		if provider, _ := router.ForCurrency(currency); provider != "paystack" {
			t.Fatalf("%s should route to paystack, got %q", currency, provider)
		}
	}
	for _, currency := range []string{"TZS", "UGX", "RWF", "ZMW", "BWP", "MUR", "USD"} {
		if provider, _ := router.ForCurrency(currency); provider != "dpo" {
			t.Fatalf("%s should route to dpo, got %q", currency, provider)
		}
	}

	paystackOnly := NewGatewayRouter(routerStubGateway{true}, routerStubGateway{false})
	if provider, _ := paystackOnly.ForCurrency("TZS"); provider != "paystack" {
		t.Fatalf("unconfigured DPO should fall back to configured paystack, got %q", provider)
	}
	none := NewGatewayRouter(routerStubGateway{false}, routerStubGateway{false})
	if provider, gateway := none.ForCurrency("NGN"); provider != "" || gateway != nil {
		t.Fatalf("no configured gateway should return none, got %q %v", provider, gateway)
	}
}

func TestLocalizedFundingRoutesToDPO(t *testing.T) {
	db := testDB(t)
	if db == nil {
		return
	}
	business := models.Business{
		Name: "DPO funding " + uuid.NewString()[:8], BusinessType: "retail",
		Country: "TZ", Currency: "TZS", Status: models.BusinessStatusActive,
	}
	if err := db.Create(&business).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM wallet_transactions WHERE business_id = ?", business.ID)
		db.Exec("DELETE FROM business_wallets WHERE business_id = ?", business.ID)
		db.Exec("DELETE FROM businesses WHERE id = ?", business.ID)
	})

	repo := NewRepository(db)
	service := NewService(repo, nil, nil, Config{Currency: "NGN", MinFundingMinor: 1000000}, slog.Default())
	service.UseGatewayRouter(NewGatewayRouter(routerStubGateway{true}, routerStubGateway{true}))

	funding, err := service.StartFunding(context.Background(), business.ID, 2000000, "owner@example.com")
	if err != nil {
		t.Fatalf("start localized funding: %v", err)
	}
	if funding.Currency != "TZS" {
		t.Fatalf("funding currency %q, want TZS", funding.Currency)
	}
	if funding.MinFundingMinor <= 0 {
		t.Fatalf("expected a converted TZS minimum, got %d", funding.MinFundingMinor)
	}
	intent, err := repo.TransactionByReference(context.Background(), funding.Reference)
	if err != nil {
		t.Fatalf("load funding intent: %v", err)
	}
	if intent.Provider != "dpo" {
		t.Fatalf("TZS funding routed to %q, want dpo", intent.Provider)
	}

	if _, err := service.StartFunding(context.Background(), business.ID, 1, "owner@example.com"); err == nil {
		t.Fatal("expected funding below the localized minimum to fail")
	}
}

func TestDPOWebhookRoutesSubscriptionReferenceToFallback(t *testing.T) {
	db := testDB(t)
	service := NewService(NewRepository(db), nil, nil, Config{}, slog.Default())
	called := ""
	service.SetPaymentFallback(func(_ context.Context, provider, reference string) error {
		called = provider + ":" + reference
		return nil
	})
	body := []byte(`<API3G><CompanyRef>subchk_fallback</CompanyRef></API3G>`)
	if err := service.HandleDPOWebhook(context.Background(), body); err != nil {
		t.Fatalf("handle DPO webhook: %v", err)
	}
	if called != "dpo:subchk_fallback" {
		t.Fatalf("expected subscription fallback, got %q", called)
	}
}

func TestDPOWebhookPayloadParsing(t *testing.T) {
	var payload dpoWebhookPayload
	body := []byte(`<API3G><CompanyRef>wal_1</CompanyRef><TransToken>tok_1</TransToken></API3G>`)
	if err := xml.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.CompanyRef != "wal_1" || payload.TransToken != "tok_1" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}
