package analytics

import (
	"context"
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
	"github.com/kuipid01/bizup/internal/platform/access"
)

type stubEntitlements struct {
	ent *access.BusinessEntitlements
}

func (s stubEntitlements) Entitlements(context.Context, uuid.UUID) (*access.BusinessEntitlements, error) {
	return s.ent, nil
}

func analyticsTestDB(t *testing.T) *gorm.DB {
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
		t.Fatalf("postgres required: %v", err)
	}
	return db
}

func TestResolveTimezoneAndPeriodWindow(t *testing.T) {
	tz, loc := ResolveTimezone([]byte(`{"timezone":"Africa/Lagos"}`), "NG")
	if tz != "Africa/Lagos" || loc.String() != "Africa/Lagos" {
		t.Fatalf("got tz=%s loc=%s", tz, loc)
	}
	tzFallback, _ := ResolveTimezone(nil, "KE")
	if tzFallback != "Africa/Nairobi" {
		t.Fatalf("got fallback tz=%s, want Africa/Nairobi", tzFallback)
	}

	now := time.Date(2026, 12, 17, 23, 30, 0, 0, time.UTC) // 00:30 Dec 18 in Africa/Lagos
	w, err := ResolvePeriodWindow("today", "", "", "", tz, loc, now)
	if err != nil {
		t.Fatalf("ResolvePeriodWindow: %v", err)
	}
	if w.LocalStart.Format("2006-01-02") != "2026-12-18" {
		t.Fatalf("local start = %s, want 2026-12-18", w.LocalStart.Format("2006-01-02"))
	}
}

func TestMetricDefinitionsIntegrity(t *testing.T) {
	defs := MetricDefinitions()
	if len(defs) < 15 {
		t.Fatalf("expected >= 15 metric definitions, got %d", len(defs))
	}
	hasProfitUnavailable := false
	for _, d := range defs {
		if d.Key == "gross_profit" && !d.Measurable {
			hasProfitUnavailable = true
		}
		if strings.TrimSpace(d.Formula) == "" || strings.TrimSpace(d.Definition) == "" {
			t.Fatalf("metric %s missing definition or formula", d.Key)
		}
	}
	if !hasProfitUnavailable {
		t.Fatal("gross_profit must explicitly be marked Measurable=false until COGS exists")
	}
}

func TestAnalyticsEndToEndIsolationCurrencyRefundsAndEntitlements(t *testing.T) {
	db := analyticsTestDB(t)
	ctx := context.Background()

	bizA := uuid.New()
	bizB := uuid.New()
	cust1 := uuid.New()
	cust2 := uuid.New()
	prod1 := uuid.New()
	catID := uuid.New()
	schemaID := uuid.New()
	convID := uuid.New()

	if err := db.Create(&models.Business{
		ID: bizA, Name: "Lagos Boutique", BusinessType: "fashion",
		Country: "NG", Currency: "NGN", Metadata: models.JSONB(`{"timezone":"Africa/Lagos"}`),
		Status: models.BusinessStatusActive,
	}).Error; err != nil {
		t.Fatalf("create bizA: %v", err)
	}
	if err := db.Create(&models.Business{
		ID: bizB, Name: "Other Store", BusinessType: "retail",
		Country: "KE", Currency: "KES", Status: models.BusinessStatusActive,
	}).Error; err != nil {
		t.Fatalf("create bizB: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM businesses WHERE id IN ?", []uuid.UUID{bizA, bizB})
		db.Exec("DELETE FROM categories WHERE id = ?", catID)
	})

	db.Exec(`INSERT INTO categories (id, business_id, key, name) VALUES (?, ?, ?, 'Dresses')`, catID, bizA, "dresses-"+catID.String()[:8])
	db.Exec(`INSERT INTO category_attribute_schema_versions (id, category_id, version, status, published_at) VALUES (?, ?, 1, 'published', NOW())`, schemaID, catID)
	db.Exec(`INSERT INTO products (id, business_id, category_id, schema_version_id, title, status) VALUES (?, ?, ?, ?, 'Silk Gown', 'active')`, prod1, bizA, catID, schemaID)

	db.Exec(`INSERT INTO customers (id, business_id, first_name, last_name, phone) VALUES (?, ?, 'Ada', 'Obi', '+2348011111111')`, cust1, bizA)
	db.Exec(`INSERT INTO customers (id, business_id, first_name, last_name, phone) VALUES (?, ?, 'Tunde', 'Bello', '+2348022222222')`, cust2, bizA)
	db.Exec(`INSERT INTO conversations (id, business_id, customer_id, channel, status) VALUES (?, ?, ?, 'whatsapp', 'assistant')`, convID, bizA, cust1)

	now := time.Now().UTC()
	// Paid NGN order linked to conversation (10000 kobo)
	ordPaid := uuid.New()
	db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total, payment_status, payment_method, order_status, source, conversation_id, paid_at, created_at, updated_at)
		VALUES (?, ?, ?, 'ORD-1', 'NGN', 10000, 10000, 'paid', 'card', 'completed', 'whatsapp', ?, ?, ?, ?)`,
		ordPaid, bizA, cust1, convID, now, now, now)
	db.Exec(`INSERT INTO order_items (order_id, product_id, product_name, quantity, unit_price, total) VALUES (?, ?, 'Silk Gown', 2, 5000, 10000)`, ordPaid, prod1)

	// Refunded NGN order (4000 kobo)
	ordRefund := uuid.New()
	db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total, payment_status, payment_method, order_status, source, refunded_at, refunded_amount_minor, created_at, updated_at)
		VALUES (?, ?, ?, 'ORD-2', 'NGN', 4000, 4000, 'refunded', 'bank_transfer', 'processing', 'manual', ?, 4000, ?, ?)`,
		ordRefund, bizA, cust2, now, now, now)

	// Cancelled NGN order (must NOT count toward gross order value or paid revenue)
	ordCancel := uuid.New()
	db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total, payment_status, order_status, source, cancelled_at, created_at, updated_at)
		VALUES (?, ?, ?, 'ORD-3', 'NGN', 7000, 7000, 'pending', 'cancelled', 'manual', ?, ?, ?)`,
		ordCancel, bizA, cust2, now, now, now)

	// Foreign currency order in USD (must NOT mix into NGN total)
	ordUSD := uuid.New()
	db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total, payment_status, order_status, source, paid_at, created_at, updated_at)
		VALUES (?, ?, ?, 'ORD-4', 'USD', 5000, 5000, 'paid', 'completed', 'manual', ?, ?, ?)`,
		ordUSD, bizA, cust1, now, now, now)

	// Other business order (must NEVER leak into bizA)
	ordOther := uuid.New()
	db.Exec(`INSERT INTO orders (id, business_id, order_number, currency, subtotal, total, payment_status, order_status, paid_at, created_at, updated_at)
		VALUES (?, ?, 'ORD-B1', 'NGN', 999900, 999900, 'paid', 'completed', ?, ?, ?)`,
		ordOther, bizB, now, now, now)

	repo := NewRepository(db)
	svc := NewService(repo, nil)
	svc.SetEntitlements(stubEntitlements{ent: &access.BusinessEntitlements{
		BusinessID: bizA, Subscribed: true, Features: map[string]bool{"advanced_analytics": true},
	}})

	ov, err := svc.Overview(ctx, bizA, QueryParams{Range: "30d", Compare: true})
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.PaidRevenue.Current != 10000 {
		t.Fatalf("PaidRevenue = %d, want 10000", ov.PaidRevenue.Current)
	}
	if ov.RefundedAmount.Current != 4000 {
		t.Fatalf("RefundedAmount = %d, want 4000", ov.RefundedAmount.Current)
	}
	if ov.NetRevenue.Current != 6000 {
		t.Fatalf("NetRevenue = %d, want 6000", ov.NetRevenue.Current)
	}
	if !ov.Meta.MixedCurrencies {
		t.Fatal("expected MixedCurrencies=true when USD and NGN orders both exist")
	}
	if ov.Conversations.Current != 1 || ov.ConversationConversion.Current != 100 {
		t.Fatalf("expected 1 conversation with 100%% linked conversion, got conv=%d rate=%.2f", ov.Conversations.Current, ov.ConversationConversion.Current)
	}

	// Entitlement enforcement: Starter plan cannot access advanced endpoints.
	svc.SetEntitlements(stubEntitlements{ent: &access.BusinessEntitlements{
		BusinessID: bizA, Subscribed: true, Features: map[string]bool{"advanced_analytics": false},
	}})
	if _, err := svc.Revenue(ctx, bizA, QueryParams{Range: "30d"}); err == nil {
		t.Fatal("expected Revenue endpoint to reject Starter plan without advanced_analytics")
	}
	if _, err := svc.Overview(ctx, bizA, QueryParams{Range: "30d"}); err != nil {
		t.Fatalf("Starter plan must retain basic Overview access: %v", err)
	}

	// Re-enable premium & test Business Recap generation + snapshot reproducibility.
	svc.SetEntitlements(stubEntitlements{ent: &access.BusinessEntitlements{
		BusinessID: bizA, Subscribed: true, Features: map[string]bool{"advanced_analytics": true},
	}})
	recap, err := svc.GenerateRecap(ctx, bizA, "month", now.Format("2006-01"), true)
	if err != nil {
		t.Fatalf("GenerateRecap: %v", err)
	}
	if recap.Status != "ready" || recap.VideoDurationSeconds < 120 {
		t.Fatalf("recap status=%s duration=%d", recap.Status, recap.VideoDurationSeconds)
	}
}
