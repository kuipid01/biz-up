package deliveryhub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
)

type testEncryptor struct{}

func (testEncryptor) Encrypt(plaintext string) (string, error) { return "test:" + plaintext, nil }
func (testEncryptor) Decrypt(ciphertext string) (string, error) {
	return strings.TrimPrefix(ciphertext, "test:"), nil
}

func liveTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	port := os.Getenv("DB_PORT")
	if port == "" {
		port = "5432"
	}
	user := os.Getenv("DB_USER")
	if user == "" {
		user = "postgres"
	}
	host := os.Getenv("DB_HOST")
	if host == "" {
		host = "localhost"
	}
	name := os.Getenv("DB_NAME")
	if name == "" {
		name = "bizup"
	}
	password := os.Getenv("DB_PASSWORD")
	if password == "" {
		password = "postgres"
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     fmt.Sprintf("%s:%s", host, port),
		Path:     "/" + name,
		RawQuery: "sslmode=disable",
	}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Fatalf("postgres is required for this test: %v", err)
	}
	return db
}

func seedBusiness(t *testing.T, db *gorm.DB) uuid.UUID {
	t.Helper()
	id := uuid.New()
	biz := models.Business{
		ID: id, Name: "Lifecycle Store", BusinessType: "retail",
		Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive,
	}
	if err := db.Create(&biz).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	return id
}

func seedOrder(t *testing.T, db *gorm.DB, businessID uuid.UUID, total int64) uuid.UUID {
	t.Helper()
	id := uuid.New()
	err := db.Exec(`INSERT INTO orders (id, business_id, order_number, currency, subtotal, total, payment_status, order_status, source)
		VALUES (?, ?, ?, 'NGN', ?, ?, 'pending', 'pending', 'manual')`,
		id, businessID, "T-"+id.String()[:12], total, total).Error
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	return id
}

func liveService(t *testing.T, db *gorm.DB, businessID uuid.UUID) (*Service, *HubView) {
	t.Helper()
	svc := NewService(NewRepository(db))
	svc.SetEncryptor(testEncryptor{})
	hub, err := svc.GetHub(context.Background(), businessID)
	if err != nil {
		t.Fatalf("get hub: %v", err)
	}
	lat, lng := 6.5244, 3.3792
	_ = hub
	if err := svc.repo.UpdateSettings(context.Background(), businessID, map[string]any{
		"status":          StatusLive,
		"mode":            ModeDeliveryPickup,
		"active_method":   MethodFlat,
		"origin_lat":      lat,
		"origin_lng":      lng,
		"max_fee_minor":   400000,
		"free_over_minor": 0,
		"round_to_minor":  5000,
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	hub, err = svc.GetHub(context.Background(), businessID)
	if err != nil {
		t.Fatalf("get hub after update: %v", err)
	}
	return svc, hub
}

func cleanupBusiness(t *testing.T, db *gorm.DB, businessID uuid.UUID) {
	t.Helper()
	t.Cleanup(func() {
		db.Exec("DELETE FROM delivery_provider_event WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_events WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM order_deliveries WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_quote WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_provider_link WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM orders WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_settings WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_method_config WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_zone WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})
}

func TestQuoteLifecycleAgainstPostgres(t *testing.T) {
	db := liveTestDB(t)
	businessID := seedBusiness(t, db)
	cleanupBusiness(t, db, businessID)
	svc, _ := liveService(t, db, businessID)
	ctx := context.Background()
	destination := Point{Lat: 6.60, Lng: 3.40}

	orderID := seedOrder(t, db, businessID, 500000)
	quote, err := svc.CheckoutQuote(ctx, businessID, destination, 500000)
	if err != nil || quote == nil || !quote.OK {
		t.Fatalf("checkout quote: %+v %v", quote, err)
	}
	record, err := svc.AcceptCheckoutQuote(ctx, businessID, orderID, nil, destination, 500000, quote.InputsHash)
	if err != nil {
		t.Fatalf("accept quote: %v", err)
	}
	if record.Status != "accepted" || record.FeeMinor != quote.FeeMinor || len(record.Breakdown) == 0 {
		t.Fatalf("accepted record = %+v", record)
	}
	var order struct {
		DeliveryQuoteID *uuid.UUID
		DeliveryState   string
	}
	if err := db.Table("orders").Select("delivery_quote_id, delivery_state").Where("id = ?", orderID).Take(&order).Error; err != nil {
		t.Fatalf("load order: %v", err)
	}
	if order.DeliveryQuoteID == nil || *order.DeliveryQuoteID != record.ID || order.DeliveryState != "awaiting_payment" {
		t.Fatalf("order link = %+v", order)
	}

	// The page quote is stored and reused when the customer pays.
	reuseOrder := seedOrder(t, db, businessID, 500000)
	pageQuote, err := svc.OfferCheckoutQuote(ctx, businessID, destination, 500000)
	if err != nil || pageQuote == nil || !pageQuote.OK {
		t.Fatalf("offer quote: %+v %v", pageQuote, err)
	}
	var offeredRow struct{ ID uuid.UUID }
	if err := db.Table("delivery_quote").Select("id").
		Where("business_id = ? AND order_id IS NULL AND status = 'offered' AND inputs_hash = ?", businessID, pageQuote.InputsHash).
		Take(&offeredRow).Error; err != nil {
		t.Fatalf("find offered quote: %v", err)
	}
	offeredID := offeredRow.ID
	reused, err := svc.AcceptCheckoutQuote(ctx, businessID, reuseOrder, nil, destination, 500000, pageQuote.InputsHash)
	if err != nil {
		t.Fatalf("reuse quote: %v", err)
	}
	if reused.ID != offeredID || reused.Status != "accepted" || reused.OrderID == nil || *reused.OrderID != reuseOrder {
		t.Fatalf("offered quote was not reused: %+v (want %s)", reused, offeredID)
	}

	// A changed hash supersedes the old offered quote and returns a fresh one.
	changeOrder := seedOrder(t, db, businessID, 500000)
	stale := &QuoteRecord{
		BusinessID: businessID, OrderID: &changeOrder, Method: MethodFlat,
		FeeMinor: 1, Currency: "NGN", Status: "offered",
		InputsHash: strings.Repeat("a", 64), ExpiresAt: time.Now().Add(10 * time.Minute),
		Breakdown: models.JSONB(`[]`), Applied: models.JSONB(`[]`),
	}
	if err := svc.repo.CreateQuote(ctx, stale); err != nil {
		t.Fatalf("seed stale quote: %v", err)
	}
	_, err = svc.AcceptCheckoutQuote(ctx, businessID, changeOrder, nil, destination, 500000, strings.Repeat("a", 64))
	var staleErr *StaleQuoteError
	if !errors.As(err, &staleErr) || staleErr.Fresh == nil {
		t.Fatalf("expected stale error with a fresh quote, got %v", err)
	}
	if staleErr.Reason != "fee_changed" || staleErr.Fresh.FeeMinor != quote.FeeMinor {
		t.Fatalf("stale error = %+v", staleErr)
	}
	var oldStatus string
	db.Table("delivery_quote").Select("status").Where("id = ?", stale.ID).Scan(&oldStatus)
	if oldStatus != "superseded" {
		t.Fatalf("old quote status = %s, want superseded", oldStatus)
	}
	var offeredCount int64
	db.Table("delivery_quote").Where("order_id = ? AND status = 'offered' AND inputs_hash = ?", changeOrder, quote.InputsHash).Count(&offeredCount)
	if offeredCount != 1 {
		t.Fatalf("fresh offered quotes = %d, want 1", offeredCount)
	}

	// An expired quote cannot be paid; the fresh quote comes back.
	expiredOrder := seedOrder(t, db, businessID, 500000)
	expiredQuote, err := svc.OfferCheckoutQuote(ctx, businessID, destination, 500000)
	if err != nil || expiredQuote == nil || !expiredQuote.OK {
		t.Fatalf("offer for expiry: %+v %v", expiredQuote, err)
	}
	var expiredRow struct{ ID uuid.UUID }
	db.Table("delivery_quote").Select("id").Where("business_id = ? AND order_id IS NULL AND inputs_hash = ?", businessID, expiredQuote.InputsHash).Take(&expiredRow)
	expiredID := expiredRow.ID
	db.Exec("UPDATE delivery_quote SET expires_at = ? WHERE id = ?", time.Now().Add(-time.Minute), expiredID)
	_, err = svc.AcceptCheckoutQuote(ctx, businessID, expiredOrder, nil, destination, 500000, expiredQuote.InputsHash)
	if !errors.As(err, &staleErr) || staleErr.Reason != "quote_expired" || staleErr.Fresh == nil {
		t.Fatalf("expected expiry rejection with fresh quote, got %v", err)
	}
	var expiredStatus string
	db.Table("delivery_quote").Select("status").Where("id = ?", expiredID).Scan(&expiredStatus)
	if expiredStatus != "expired" {
		t.Fatalf("expired quote status = %s, want expired", expiredStatus)
	}
}

func seedDelivery(t *testing.T, db *gorm.DB, businessID, orderID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	err := db.Exec(`INSERT INTO order_deliveries (id, business_id, order_id, status, recipient, address_line_1)
		VALUES (?, ?, ?, 'unassigned', 'Ada', '1 Test Road')`, id, businessID, orderID).Error
	if err != nil {
		t.Fatalf("create delivery: %v", err)
	}
	return id
}

func seedProviderQuote(t *testing.T, db *gorm.DB, businessID, orderID uuid.UUID, provider string) {
	t.Helper()
	quote := &QuoteRecord{
		BusinessID: businessID, OrderID: &orderID, Method: MethodProvider,
		FeeMinor: 200000, Currency: "NGN", Status: "accepted", Provider: provider,
		InputsHash: strings.Repeat("b", 64), ExpiresAt: time.Now().Add(time.Hour),
		Breakdown: models.JSONB(`[]`), Applied: models.JSONB(`[]`),
	}
	if err := NewRepository(db).CreateQuote(context.Background(), quote); err != nil {
		t.Fatalf("seed provider quote: %v", err)
	}
	db.Exec("UPDATE orders SET delivery_quote_id = ? WHERE id = ?", quote.ID, orderID)
}

func providerLink(t *testing.T, db *gorm.DB, businessID uuid.UUID, provider string, secret string) uuid.UUID {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"api_key": "test-key", "webhook_secret": secret})
	link := &ProviderLink{
		BusinessID: businessID, Provider: provider, Credentials: "test:" + string(raw),
		Enabled: true, MarkupType: "none", Priority: 10,
	}
	if err := NewRepository(db).SaveProviderLink(context.Background(), link); err != nil {
		t.Fatalf("save provider link: %v", err)
	}
	return link.ID
}

func signWebhook(payload []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestProviderBookingAndWebhookAgainstPostgres(t *testing.T) {
	db := liveTestDB(t)
	businessID := seedBusiness(t, db)
	cleanupBusiness(t, db, businessID)
	svc, _ := liveService(t, db, businessID)
	ctx := context.Background()
	orderID := seedOrder(t, db, businessID, 500000)
	seedDelivery(t, db, businessID, orderID)
	seedProviderQuote(t, db, businessID, orderID, "stub")
	linkID := providerLink(t, db, businessID, "stub", "webhook-secret")

	reference, err := svc.BookProviderOrder(ctx, businessID, orderID)
	if err != nil {
		t.Fatalf("book provider: %v", err)
	}
	if reference == "" {
		t.Fatal("booking returned no reference")
	}
	again, err := svc.BookProviderOrder(ctx, businessID, orderID)
	if err != nil || again != reference {
		t.Fatalf("idempotent booking = %q, %v; want %q", again, err, reference)
	}

	payload := []byte(fmt.Sprintf(`{"event":"rider_assigned","reference":%q,"rider_name":"Ada"}`, reference))
	if err := svc.ProcessProviderWebhook(ctx, linkID, payload, signWebhook(payload, "webhook-secret")); err != nil {
		t.Fatalf("webhook: %v", err)
	}
	if err := svc.ProcessProviderWebhook(ctx, linkID, payload, signWebhook(payload, "webhook-secret")); err != nil {
		t.Fatalf("duplicate webhook: %v", err)
	}

	var delivery struct {
		Status             string
		ProviderBookingRef string
		ProviderStatus     string
	}
	db.Table("order_deliveries").Select("status, provider_booking_ref, provider_status").Where("order_id = ?", orderID).Take(&delivery)
	if delivery.Status != "assigned" || delivery.ProviderBookingRef != reference || delivery.ProviderStatus != "rider_assigned" {
		t.Fatalf("delivery after webhook = %+v", delivery)
	}
	var eventCount int64
	db.Table("delivery_provider_event").Where("link_id = ? AND provider_ref = ?", linkID, reference).Count(&eventCount)
	if eventCount != 1 {
		t.Fatalf("provider events = %d, want 1 after replay", eventCount)
	}
	var deliveryEvents int64
	db.Table("delivery_events").Where("delivery_id = ? AND event_type = 'provider'", deliveryIDForOrder(t, db, orderID)).Count(&deliveryEvents)
	if deliveryEvents != 1 {
		t.Fatalf("delivery events = %d, want 1 after replay", deliveryEvents)
	}

	bad := []byte(fmt.Sprintf(`{"event":"delivered","reference":%q}`, reference))
	if err := svc.ProcessProviderWebhook(ctx, linkID, bad, "not-a-signature"); err == nil {
		t.Fatal("invalid signature was accepted")
	}
}

func deliveryIDForOrder(t *testing.T, db *gorm.DB, orderID uuid.UUID) uuid.UUID {
	t.Helper()
	var row struct{ ID uuid.UUID }
	if err := db.Table("order_deliveries").Select("id").Where("order_id = ?", orderID).Take(&row).Error; err != nil {
		t.Fatalf("delivery id: %v", err)
	}
	return row.ID
}

type failingProvider struct{}

func (failingProvider) Slug() string        { return "alwaysfail" }
func (failingProvider) DisplayName() string { return "Always failing" }
func (failingProvider) Quote(context.Context, string, ProviderQuoteRequest) (ProviderQuote, error) {
	return ProviderQuote{}, errors.New("down")
}
func (failingProvider) Book(context.Context, string, ProviderBookingRequest) (ProviderBooking, error) {
	return ProviderBooking{}, errors.New("provider refused the booking")
}
func (failingProvider) ParseWebhook([]byte) (ProviderEvent, error) {
	return ProviderEvent{}, errors.New("not supported")
}

func TestProviderBookingFailureSurfaces(t *testing.T) {
	RegisterProvider(failingProvider{})
	db := liveTestDB(t)
	businessID := seedBusiness(t, db)
	cleanupBusiness(t, db, businessID)
	svc, _ := liveService(t, db, businessID)
	ctx := context.Background()
	orderID := seedOrder(t, db, businessID, 500000)
	seedDelivery(t, db, businessID, orderID)
	seedProviderQuote(t, db, businessID, orderID, "alwaysfail")
	providerLink(t, db, businessID, "alwaysfail", "secret")

	if _, err := svc.BookProviderOrder(ctx, businessID, orderID); err == nil {
		t.Fatal("expected a booking failure")
	}
	var status string
	db.Table("order_deliveries").Select("provider_status").Where("order_id = ?", orderID).Scan(&status)
	if status != "booking_failed" {
		t.Fatalf("provider_status = %q, want booking_failed", status)
	}
}
