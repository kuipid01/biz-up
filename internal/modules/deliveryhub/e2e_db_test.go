package deliveryhub_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/deliveries"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

type e2eEncryptor struct{}

func (e2eEncryptor) Encrypt(value string) (string, error) { return "enc:" + value, nil }
func (e2eEncryptor) Decrypt(value string) (string, error) {
	return value[4:], nil
}

func e2eDB(t *testing.T) *gorm.DB {
	t.Helper()
	port, user, host, name, password := os.Getenv("DB_PORT"), os.Getenv("DB_USER"), os.Getenv("DB_HOST"), os.Getenv("DB_NAME"), os.Getenv("DB_PASSWORD")
	if port == "" {
		port = "5432"
	}
	if user == "" {
		user = "postgres"
	}
	if host == "" {
		host = "localhost"
	}
	if name == "" {
		name = "bizup"
	}
	if password == "" {
		password = "postgres"
	}
	dsn := (&url.URL{Scheme: "postgres", User: url.UserPassword(user, password),
		Host: fmt.Sprintf("%s:%s", host, port), Path: "/" + name, RawQuery: "sslmode=disable"}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Fatalf("postgres is required: %v", err)
	}
	return db
}

func TestEndToEndPaidOrderAgainstPostgres(t *testing.T) {
	db := e2eDB(t)
	ctx := context.Background()
	businessID, customerID, addressID, orderID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if err := db.Create(&models.Business{ID: businessID, Name: "E2E Store", BusinessType: "retail",
		Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}).Error; err != nil {
		t.Fatalf("business: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM delivery_provider_event WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_events WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM order_deliveries WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_quote WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_provider_link WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM orders WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM customer_addresses WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM customers WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM delivery_settings WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})

	if err := db.Exec(`INSERT INTO customers (id, business_id, status, first_name) VALUES (?, ?, 'active', 'Ada')`,
		customerID, businessID).Error; err != nil {
		t.Fatalf("customer: %v", err)
	}
	if err := db.Exec(`INSERT INTO customer_addresses (id, business_id, customer_id, recipient, phone, address_line_1, city, state, country, latitude, longitude)
		VALUES (?, ?, ?, 'Ada', '08000000000', '1 Test Road', 'Lagos', 'Lagos', 'NG', 6.60, 3.40)`,
		addressID, businessID, customerID).Error; err != nil {
		t.Fatalf("address: %v", err)
	}
	if err := db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total, payment_status, order_status, source)
		VALUES (?, ?, ?, ?, 'NGN', 500000, 500000, 'pending', 'pending', 'manual')`,
		orderID, businessID, customerID, "E2E-"+orderID.String()[:10]).Error; err != nil {
		t.Fatalf("order: %v", err)
	}

	hubService := deliveryhub.NewService(deliveryhub.NewRepository(db))
	hubService.SetEncryptor(e2eEncryptor{})
	if _, err := hubService.GetHub(ctx, businessID); err != nil {
		t.Fatalf("hub: %v", err)
	}
	if err := db.Exec(`UPDATE delivery_settings SET status='live', mode='delivery_pickup', active_method='provider',
		origin_lat=6.5244, origin_lng=3.3792, max_fee_minor=400000, free_over_minor=0, round_to_minor=5000
		WHERE business_id = ?`, businessID).Error; err != nil {
		t.Fatalf("settings: %v", err)
	}
	if _, err := hubService.ConnectProvider(ctx, businessID, deliveryhub.ProviderInput{
		Provider: "stub", APIKey: "test-key", WebhookSecret: "e2e-secret", Priority: 10,
	}); err != nil {
		t.Fatalf("connect provider: %v", err)
	}
	var link struct{ ID uuid.UUID }
	if err := db.Table("delivery_provider_link").Select("id").Where("business_id = ?", businessID).Take(&link).Error; err != nil {
		t.Fatalf("link: %v", err)
	}

	destination := deliveryhub.Point{Lat: 6.60, Lng: 3.40}
	quote, err := hubService.OfferCheckoutQuote(ctx, businessID, destination, 500000)
	if err != nil || quote == nil || !quote.OK || quote.Provider == "" {
		t.Fatalf("provider quote: %+v %v", quote, err)
	}
	record, err := hubService.AcceptCheckoutQuote(ctx, businessID, orderID, &addressID, destination, 500000, quote.InputsHash)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if record.Provider != "stub" || record.Status != "accepted" {
		t.Fatalf("accepted = %+v", record)
	}
	total := int64(500000) + quote.FeeMinor
	if err := db.Exec("UPDATE orders SET total = ?, delivery_fee = ? WHERE id = ?", total, quote.FeeMinor, orderID).Error; err != nil {
		t.Fatalf("order total: %v", err)
	}

	orderService := orders.NewService(orders.NewRepository(db))
	if _, err := orderService.MarkPaidByReferenceAmount(ctx, businessID, "E2E-"+orderID.String()[:10], total); err != nil {
		t.Fatalf("pay: %v", err)
	}
	deliveryService := deliveries.NewService(deliveries.NewRepository(db))
	if _, err := deliveryService.Create(ctx, businessID, nil, deliveries.CreateDeliveryInput{
		OrderID: orderID, AddressID: addressID, FeeMinor: quote.FeeMinor,
	}); err != nil {
		t.Fatalf("create delivery: %v", err)
	}
	if _, err := deliveryService.Create(ctx, businessID, nil, deliveries.CreateDeliveryInput{
		OrderID: orderID, AddressID: addressID, FeeMinor: quote.FeeMinor,
	}); err == nil {
		t.Fatal("a second delivery job was accepted for one order")
	}

	reference, err := hubService.BookProviderOrder(ctx, businessID, orderID)
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	again, err := hubService.BookProviderOrder(ctx, businessID, orderID)
	if err != nil || again != reference {
		t.Fatalf("second booking = %q %v, want %q", again, err, reference)
	}
	var deliveryCount int64
	db.Table("order_deliveries").Where("business_id = ? AND order_id = ?", businessID, orderID).Count(&deliveryCount)
	if deliveryCount != 1 {
		t.Fatalf("delivery jobs = %d, want 1", deliveryCount)
	}

	payload := []byte(fmt.Sprintf(`{"event":"delivered","reference":%q}`, reference))
	sign := func() string {
		mac := hmac.New(sha256.New, []byte("e2e-secret"))
		mac.Write(payload)
		return hex.EncodeToString(mac.Sum(nil))
	}
	if err := hubService.ProcessProviderWebhook(ctx, link.ID, payload, sign()); err != nil {
		t.Fatalf("webhook: %v", err)
	}
	if err := hubService.ProcessProviderWebhook(ctx, link.ID, payload, sign()); err != nil {
		t.Fatalf("duplicate webhook: %v", err)
	}
	var delivery struct {
		Status             string
		ProviderBookingRef string
	}
	db.Table("order_deliveries").Select("status, provider_booking_ref").Where("order_id = ?", orderID).Take(&delivery)
	if delivery.Status != "delivered" || delivery.ProviderBookingRef != reference {
		t.Fatalf("delivery = %+v", delivery)
	}
	var events int64
	db.Table("delivery_provider_event").Where("link_id = ? AND provider_ref = ?", link.ID, reference).Count(&events)
	if events != 1 {
		t.Fatalf("provider events after replay = %d, want 1", events)
	}

	// Expired quote: the payment call is refused and a fresh quote comes back.
	expiredOrder := uuid.New()
	if err := db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total, payment_status, order_status, source)
		VALUES (?, ?, ?, ?, 'NGN', 500000, 500000, 'pending', 'pending', 'manual')`,
		expiredOrder, businessID, customerID, "EXP-"+expiredOrder.String()[:10]).Error; err != nil {
		t.Fatalf("expired order: %v", err)
	}
	if _, err := hubService.AcceptCheckoutQuote(ctx, businessID, expiredOrder, &addressID, destination, 500000, quote.InputsHash); err != nil {
		t.Fatalf("accept before expiry: %v", err)
	}
	db.Exec("UPDATE delivery_quote SET expires_at = ? WHERE order_id = ? AND status = 'accepted'", time.Now().Add(-time.Minute), expiredOrder)
	_, err = hubService.AcceptCheckoutQuote(ctx, businessID, expiredOrder, &addressID, destination, 500000, quote.InputsHash)
	var stale *deliveryhub.StaleQuoteError
	if !errors.As(err, &stale) || stale.Fresh == nil || stale.Reason != "quote_expired" {
		t.Fatalf("expired quote = %v", err)
	}
	var paid string
	db.Table("orders").Select("payment_status").Where("id = ?", expiredOrder).Scan(&paid)
	if paid != "pending" {
		t.Fatalf("expired quote order payment = %q, want pending", paid)
	}
}
