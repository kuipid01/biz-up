package orders

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
)

func ordersTestDB(t *testing.T) *gorm.DB {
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
		Scheme: "postgres", User: url.UserPassword(user, password),
		Host: fmt.Sprintf("%s:%s", host, port), Path: "/" + name, RawQuery: "sslmode=disable",
	}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Fatalf("postgres is required for this test: %v", err)
	}
	return db
}

func TestPaidAmountAndDuplicateWebhookAgainstPostgres(t *testing.T) {
	db := ordersTestDB(t)
	businessID := uuid.New()
	if err := db.Create(&models.Business{
		ID: businessID, Name: "Payment Store", BusinessType: "retail",
		Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive,
	}).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM orders WHERE business_id = ?", businessID)
		db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
	})

	orderID := uuid.New()
	orderNumber := "PAY-" + orderID.String()[:12]
	if err := db.Exec(`INSERT INTO orders (id, business_id, order_number, currency, subtotal, total, payment_status, order_status, source)
		VALUES (?, ?, ?, 'NGN', 100000, 100000, 'pending', 'pending', 'manual')`,
		orderID, businessID, orderNumber).Error; err != nil {
		t.Fatalf("create order: %v", err)
	}

	sink := &recordingEventSink{}
	svc := NewService(NewRepository(db))
	svc.sink = sink
	ctx := context.Background()

	if _, err := svc.MarkPaidByReferenceAmount(ctx, businessID, orderNumber, 99000); err == nil {
		t.Fatal("a short payment was accepted")
	}
	var status string
	db.Table("orders").Select("payment_status").Where("id = ?", orderID).Scan(&status)
	if status != "pending" {
		t.Fatalf("payment status after mismatch = %q, want pending", status)
	}
	if len(sink.events) != 0 {
		t.Fatalf("mismatch emitted %v", sink.events)
	}

	if _, err := svc.MarkPaidByReferenceAmountCurrency(ctx, businessID, orderNumber, 0, "NGN"); err == nil {
		t.Fatal("a zero payment was accepted")
	}
	if _, err := svc.MarkPaidByReferenceAmountCurrency(ctx, businessID, orderNumber, 100000, "USD"); err == nil {
		t.Fatal("a wrong-currency payment was accepted")
	}
	db.Table("orders").Select("payment_status").Where("id = ?", orderID).Scan(&status)
	if status != "pending" {
		t.Fatalf("payment status after invalid settlement = %q, want pending", status)
	}

	if _, err := svc.MarkPaidByReferenceAmountCurrency(ctx, businessID, orderNumber, 100000, "NGN"); err != nil {
		t.Fatalf("mark paid: %v", err)
	}
	if len(sink.events) != 1 || sink.events[0] != "order.paid" {
		t.Fatalf("first payment emitted %v", sink.events)
	}
	if _, err := svc.MarkPaidByReferenceAmount(ctx, businessID, orderNumber, 100000); err != nil {
		t.Fatalf("duplicate payment: %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("duplicate payment emitted %v, want no new event", sink.events)
	}
}
