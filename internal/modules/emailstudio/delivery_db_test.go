package emailstudio

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/modules/billing"
	"github.com/kuipid01/bizup/internal/modules/wallets"
	"github.com/kuipid01/bizup/internal/platform/email"
)

// studioDB connects to the project database. Like the workflow integration
// tests, it skips rather than fails when PostgreSQL is not running.
func studioDB(t *testing.T) *gorm.DB {
	t.Helper()
	// The service secrets live in backend/.env, the database in the project
	// root .env; load both, nearest last so it wins.
	_ = godotenv.Load("../../../../.env")
	_ = godotenv.Load("../../../.env")
	port, _ := strconv.Atoi(studioEnv("DB_PORT", "5432"))
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(studioEnv("DB_USER", "postgres"), os.Getenv("DB_PASSWORD")),
		Host:     fmt.Sprintf("%s:%d", studioEnv("DB_HOST", "localhost"), port),
		Path:     "/" + studioEnv("DB_NAME", "bizup"),
		RawQuery: "sslmode=disable",
	}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping email studio integration test: %v", err)
	}
	return db
}

func studioEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// blockingSender fakes the provider boundary: it reports when a send starts and
// waits for release, so the test can observe the queue working asynchronously.
type blockingSender struct {
	started chan struct{}
	release chan struct{}
	id      string
	err     error
	once    sync.Once
	calls   int
}

func (s *blockingSender) SendWithID(ctx context.Context, message email.Message) (string, error) {
	s.calls++
	s.once.Do(func() { close(s.started) })
	<-s.release
	return s.id, s.err
}

type staticSender struct {
	id    string
	err   error
	calls int
}

func (s *staticSender) SendWithID(ctx context.Context, message email.Message) (string, error) {
	s.calls++
	return s.id, s.err
}

type studioFixture struct {
	businessID uuid.UUID
	customerID uuid.UUID
	orderID    uuid.UUID
	orderNo    string
	email      string
}

func newStudioFixture(t *testing.T, db *gorm.DB) studioFixture {
	t.Helper()
	fixture := studioFixture{
		businessID: uuid.New(),
		customerID: uuid.New(),
		orderID:    uuid.New(),
		orderNo:    "E2E-" + uuid.NewString()[:8],
		email:      "buyer-" + uuid.NewString()[:8] + "@example.com",
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatalf("seed fixture: %v\nquery: %s", err, query)
		}
	}
	exec(`INSERT INTO businesses (id, name, business_type, country, currency) VALUES (?, ?, 'retail', 'NG', 'NGN')`,
		fixture.businessID, "Email Studio E2E")
	exec(`INSERT INTO customers (id, business_id, first_name, last_name, email) VALUES (?, ?, 'Ada', 'Okafor', ?)`,
		fixture.customerID, fixture.businessID, fixture.email)
	exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total) VALUES (?, ?, ?, ?, 'NGN', 30000, 30000)`,
		fixture.orderID, fixture.businessID, fixture.customerID, fixture.orderNo)
	exec(`INSERT INTO order_items (order_id, product_name, quantity, unit_price, total) VALUES (?, 'E2E Tote', 2, 15000, 30000)`,
		fixture.orderID)
	// A funded wallet is what production billing settles against.
	exec(`INSERT INTO business_wallets (business_id, currency, balance_minor) VALUES (?, 'NGN', 500000)`,
		fixture.businessID)
	if balance := walletBalance(t, db, fixture.businessID); balance != 500000 {
		t.Fatalf("fixture wallet was not funded: %d", balance)
	}
	t.Cleanup(func() {
		statements := []string{
			`DELETE FROM usage_events WHERE business_id = ?`,
			`DELETE FROM wallet_transactions WHERE business_id = ?`,
			`DELETE FROM wallet_reservations WHERE business_id = ?`,
			`DELETE FROM business_wallets WHERE business_id = ?`,
			`DELETE FROM email_sends WHERE business_id = ?`,
			`DELETE FROM email_template_versions WHERE business_id = ?`,
			`DELETE FROM email_templates WHERE business_id = ?`,
			`DELETE FROM email_automations WHERE business_id = ?`,
			`DELETE FROM business_email_settings WHERE business_id = ?`,
			`DELETE FROM order_items WHERE order_id = ?`,
			`DELETE FROM orders WHERE business_id = ?`,
			`DELETE FROM customers WHERE business_id = ?`,
			`DELETE FROM businesses WHERE id = ?`,
		}
		for _, statement := range statements {
			db.Exec(statement, fixture.businessID)
		}
	})
	return fixture
}

// publishedTemplate creates a template through the real service and publishes a
// version, exactly as the editor does.
func publishedTemplate(t *testing.T, svc *Service, businessID uuid.UUID, eventKey string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	template, err := svc.CreateTemplate(ctx, businessID, nil, CreateTemplateInput{
		Name: "Integration receipt", EmailType: "order_confirmation",
		Blocks: []Block{
			{ID: "h", Type: "heading", Props: map[string]any{"text": "Thanks {{customer.first_name}}"}},
			{ID: "p", Type: "text", Props: map[string]any{"text": "Order {{order.number}} is confirmed."}},
		},
	})
	if err != nil {
		t.Fatalf("create template: %v", err)
	}
	templateID := uuid.MustParse(template.ID)
	if _, err := svc.PublishTemplate(ctx, businessID, templateID, nil); err != nil {
		t.Fatalf("publish template: %v", err)
	}
	enabled := true
	subject := "Your order {{order.number}} is confirmed"
	if _, err := svc.UpdateAutomation(ctx, businessID, eventKey, UpdateAutomationInput{
		TemplateID: strPtr(templateID.String()), Subject: &subject, Enabled: &enabled,
	}); err != nil {
		t.Fatalf("enable automation: %v", err)
	}
	return templateID
}

func strPtr(value string) *string { return &value }

func TestAutomationSaveRequiresTemplateSubjectAndMatchingType(t *testing.T) {
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	svc := newStudioService(db, &staticSender{id: "msg"}, false)
	ctx := context.Background()

	createAndPublish := func(name, emailType string) uuid.UUID {
		t.Helper()
		template, err := svc.CreateTemplate(ctx, fixture.businessID, nil, CreateTemplateInput{
			Name: name, EmailType: emailType,
		})
		if err != nil {
			t.Fatalf("create %s template: %v", emailType, err)
		}
		id := uuid.MustParse(template.ID)
		if _, err := svc.PublishTemplate(ctx, fixture.businessID, id, nil); err != nil {
			t.Fatalf("publish %s template: %v", emailType, err)
		}
		return id
	}
	orderTemplateID := createAndPublish("Order confirmation", "order_confirmation")
	receiptTemplateID := createAndPublish("Payment receipt", "payment_receipt")
	subject := "Your order is confirmed"

	if _, err := svc.UpdateAutomation(ctx, fixture.businessID, "order_placed", UpdateAutomationInput{
		Subject: &subject,
	}); err == nil {
		t.Fatal("an automation with no template must not be saved")
	}
	if _, err := svc.UpdateAutomation(ctx, fixture.businessID, "order_placed", UpdateAutomationInput{
		TemplateID: strPtr(orderTemplateID.String()),
	}); err == nil {
		t.Fatal("an automation with no subject must not be saved")
	}
	if _, err := svc.UpdateAutomation(ctx, fixture.businessID, "order_placed", UpdateAutomationInput{
		TemplateID: strPtr(receiptTemplateID.String()), Subject: &subject,
	}); err == nil {
		t.Fatal("an automation must reject a template of another email type")
	}
	if _, err := svc.UpdateAutomation(ctx, fixture.businessID, "order_placed", UpdateAutomationInput{
		TemplateID: strPtr(""), Subject: &subject,
	}); err == nil {
		t.Fatal("clearing the template must not be allowed")
	}
	enabled := false
	dto, err := svc.UpdateAutomation(ctx, fixture.businessID, "order_placed", UpdateAutomationInput{
		TemplateID: strPtr(orderTemplateID.String()), Subject: &subject, Enabled: &enabled,
	})
	if err != nil {
		t.Fatalf("valid automation save: %v", err)
	}
	if dto.EmailType != "order_confirmation" || dto.TemplateID != orderTemplateID.String() {
		t.Fatalf("saved automation has email_type=%q template_id=%q", dto.EmailType, dto.TemplateID)
	}

	list, err := svc.Automations(ctx, fixture.businessID)
	if err != nil {
		t.Fatalf("list automations: %v", err)
	}
	for _, automation := range list {
		if automation.EmailType == "" {
			t.Fatalf("%s automation has no email type", automation.EventKey)
		}
		if automation.EventKey == "low_stock" {
			if automation.Available {
				t.Fatal("low_stock must stay unavailable until stock is tracked")
			}
			continue
		}
		if !automation.Available {
			t.Fatalf("%s automation should be available", automation.EventKey)
		}
	}
}

func newStudioService(db *gorm.DB, sender Sender, live bool) *Service {
	return NewService(
		NewRepository(db),
		sender,
		billing.New(billing.NewRepository(db), wallets.NewRepository(db), billing.Config{Currency: "NGN"}),
		slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
		Config{
			Provider: "brevo", Live: live,
			DefaultFrom: "sender@example.com", DefaultFromName: "Biztika",
			StoreBaseURL: "http://localhost:3000",
		},
	)
}

func orderPayload(fixture studioFixture) map[string]any {
	return map[string]any{"order": map[string]any{"id": fixture.orderID.String()}}
}

func waitForSend(t *testing.T, db *gorm.DB, businessID uuid.UUID, entityID string) Send {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		var send Send
		err := db.Where("business_id = ? AND entity_id = ?", businessID, entityID).Take(&send).Error
		if err == nil && send.Status != "queued" {
			return send
		}
		lastErr = err
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("email send for entity %s never reached a final status: %v", entityID, lastErr)
	return Send{}
}

func drain(t *testing.T, svc *Service) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	svc.Drain(ctx)
}

func deliveryUsageCount(t *testing.T, db *gorm.DB, businessID uuid.UUID) int64 {
	t.Helper()
	var count int64
	if err := db.Table("usage_events").
		Where("business_id = ? AND service_key = 'email_delivery'", businessID).
		Count(&count).Error; err != nil {
		t.Fatalf("count usage events: %v", err)
	}
	return count
}

func walletBalance(t *testing.T, db *gorm.DB, businessID uuid.UUID) int64 {
	t.Helper()
	var balance int64
	if err := db.Table("business_wallets").Select("balance_minor").
		Where("business_id = ?", businessID).Take(&balance).Error; err != nil {
		t.Fatalf("read wallet balance: %v", err)
	}
	return balance
}

// TestEmailDeliveryRunsOffTheDispatcher proves the event handler returns before
// the provider answers: the dispatcher is never blocked by a slow send.
func TestEmailDeliveryRunsOffTheDispatcher(t *testing.T) {
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	sender := &blockingSender{
		started: make(chan struct{}), release: make(chan struct{}),
		id: "brevo-msg-async",
	}
	svc := newStudioService(db, sender, true)
	publishedTemplate(t, svc, fixture.businessID, "order_placed")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx)

	start := time.Now()
	svc.HandleEvent(ctx, fixture.businessID, "order.created", orderPayload(fixture))
	elapsed := time.Since(start)
	if elapsed > 250*time.Millisecond {
		t.Fatalf("HandleEvent blocked for %s; the dispatcher would have stalled", elapsed)
	}

	select {
	case <-sender.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the delivery worker never called the provider")
	}

	// The provider is still holding the send. The row exists as "queued" —
	// that is the record of the attempt — but it has not been accepted, so the
	// caller is genuinely free of the network call.
	var inFlight Send
	if err := db.Where("business_id = ? AND entity_id = ?", fixture.businessID, fixture.orderID.String()).Take(&inFlight).Error; err != nil {
		t.Fatalf("the queued send was not recorded: %v", err)
	}
	if inFlight.Status != "queued" {
		t.Fatalf("send reached %q while the provider call was still open", inFlight.Status)
	}

	close(sender.release)
	drain(t, svc)
	send := waitForSend(t, db, fixture.businessID, fixture.orderID.String())
	if send.Status != "accepted" {
		t.Fatalf("want accepted, got %q (%s)", send.Status, send.Error)
	}
	if send.ProviderMessageID != "brevo-msg-async" {
		t.Fatalf("provider message id not stored: %q", send.ProviderMessageID)
	}
	if send.DryRun {
		t.Fatal("a live send must not be flagged as a dry run")
	}
	t.Logf("HandleEvent returned in %s while the provider call was still open", elapsed)
}

// TestEmailDeliveryBillingNeedsProviderID is the billing rule: a charge exists
// only when the provider hands back a message id.
func TestEmailDeliveryBillingNeedsProviderID(t *testing.T) {
	db := studioDB(t)
	billingService := billing.New(billing.NewRepository(db), wallets.NewRepository(db), billing.Config{Currency: "NGN"})
	_ = billingService

	t.Run("provider returns an id: accepted and charged", func(t *testing.T) {
		fixture := newStudioFixture(t, db)
		sender := &staticSender{id: "brevo-msg-billed"}
		svc := newStudioService(db, sender, true)
		publishedTemplate(t, svc, fixture.businessID, "order_placed")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		svc.Start(ctx)
		svc.HandleEvent(ctx, fixture.businessID, "order.created", orderPayload(fixture))

		drain(t, svc)
		send := waitForSend(t, db, fixture.businessID, fixture.orderID.String())
		if send.Status != "accepted" || send.ProviderMessageID != "brevo-msg-billed" {
			t.Fatalf("want accepted with the provider id, got %q / %q", send.Status, send.ProviderMessageID)
		}
		if count := deliveryUsageCount(t, db, fixture.businessID); count != 1 {
			t.Fatalf("want exactly one email_delivery usage event, got %d", count)
		}
		var event struct {
			ProviderReference string
			MerchantCharge    int64
		}
		if err := db.Table("usage_events").
			Select("provider_reference, merchant_charge_minor AS merchant_charge").
			Where("business_id = ? AND service_key = 'email_delivery'", fixture.businessID).
			Take(&event).Error; err != nil {
			t.Fatalf("read usage event: %v", err)
		}
		if event.ProviderReference != "brevo-msg-billed" {
			t.Fatalf("usage is not keyed on the provider id: %q", event.ProviderReference)
		}
		if event.MerchantCharge != 200 {
			t.Fatalf("want the ₦2 fixed rate (200 minor), got %d", event.MerchantCharge)
		}
		if balance := walletBalance(t, db, fixture.businessID); balance != 500000-200 {
			t.Fatalf("wallet not charged once: balance %d", balance)
		}
	})

	t.Run("provider accepts without an id: accepted and not charged", func(t *testing.T) {
		fixture := newStudioFixture(t, db)
		sender := &staticSender{id: ""}
		svc := newStudioService(db, sender, true)
		publishedTemplate(t, svc, fixture.businessID, "order_placed")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		svc.Start(ctx)
		svc.HandleEvent(ctx, fixture.businessID, "order.created", orderPayload(fixture))
		drain(t, svc)

		send := waitForSend(t, db, fixture.businessID, fixture.orderID.String())
		if send.Status != "accepted" {
			t.Fatalf("want accepted, got %q (%s)", send.Status, send.Error)
		}
		if send.ProviderMessageID != "" {
			t.Fatalf("unexpected provider id %q", send.ProviderMessageID)
		}
		if count := deliveryUsageCount(t, db, fixture.businessID); count != 0 {
			t.Fatalf("billed %d time(s) without a provider id", count)
		}
		if balance := walletBalance(t, db, fixture.businessID); balance != 500000 {
			t.Fatalf("wallet was charged without a provider id: balance %d", balance)
		}
	})

	t.Run("provider error: failed and not charged", func(t *testing.T) {
		fixture := newStudioFixture(t, db)
		sender := &staticSender{err: errors.New("provider timeout")}
		svc := newStudioService(db, sender, true)
		publishedTemplate(t, svc, fixture.businessID, "order_placed")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		svc.Start(ctx)
		svc.HandleEvent(ctx, fixture.businessID, "order.created", orderPayload(fixture))
		drain(t, svc)

		send := waitForSend(t, db, fixture.businessID, fixture.orderID.String())
		if send.Status != "failed" {
			t.Fatalf("want failed, got %q", send.Status)
		}
		if send.Error == "" {
			t.Fatal("a failed send must record a merchant-readable reason")
		}
		if count := deliveryUsageCount(t, db, fixture.businessID); count != 0 {
			t.Fatalf("billed %d time(s) for a rejected send", count)
		}
	})

	t.Run("dry run: recorded, provider untouched, not charged", func(t *testing.T) {
		fixture := newStudioFixture(t, db)
		sender := &staticSender{id: "should-never-be-used"}
		svc := newStudioService(db, sender, false)
		publishedTemplate(t, svc, fixture.businessID, "order_placed")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		svc.Start(ctx)
		svc.HandleEvent(ctx, fixture.businessID, "order.created", orderPayload(fixture))
		drain(t, svc)

		send := waitForSend(t, db, fixture.businessID, fixture.orderID.String())
		if send.Status != "dry_run" || !send.DryRun {
			t.Fatalf("want a dry_run send, got %q (dry_run=%v)", send.Status, send.DryRun)
		}
		if sender.calls != 0 {
			t.Fatalf("the provider was called %d time(s) during a dry run", sender.calls)
		}
		if count := deliveryUsageCount(t, db, fixture.businessID); count != 0 {
			t.Fatalf("a dry run was billed %d time(s)", count)
		}
	})
}

// TestEmailDeliveryDuplicateEventSendsOnce proves repeated events for the same
// order and template version do not send twice.
func TestEmailDeliveryDuplicateEventSendsOnce(t *testing.T) {
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	sender := &staticSender{id: "brevo-msg-once"}
	svc := newStudioService(db, sender, true)
	publishedTemplate(t, svc, fixture.businessID, "order_placed")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx)

	for attempt := 0; attempt < 3; attempt++ {
		svc.HandleEvent(ctx, fixture.businessID, "order.created", orderPayload(fixture))
	}
	drain(t, svc)
	send := waitForSend(t, db, fixture.businessID, fixture.orderID.String())

	time.Sleep(300 * time.Millisecond)
	var sends int64
	db.Model(&Send{}).Where("business_id = ? AND entity_id = ?", fixture.businessID, fixture.orderID.String()).Count(&sends)
	if sends != 1 {
		t.Fatalf("want one send for repeated events, got %d", sends)
	}
	if sender.calls != 1 {
		t.Fatalf("the provider was called %d time(s) for one logical email", sender.calls)
	}
	if count := deliveryUsageCount(t, db, fixture.businessID); count != 1 {
		t.Fatalf("want one charge, got %d", count)
	}
	if send.Status != "accepted" {
		t.Fatalf("want accepted, got %q", send.Status)
	}
}

// TestEmailDeliveryCustomerWithoutEmail records the reason instead of sending.
func TestEmailDeliveryCustomerWithoutEmail(t *testing.T) {
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	if err := db.Exec(`UPDATE customers SET email = NULL WHERE id = ?`, fixture.customerID).Error; err != nil {
		t.Fatalf("clear customer email: %v", err)
	}
	sender := &staticSender{id: "brevo-msg-unused"}
	svc := newStudioService(db, sender, true)
	publishedTemplate(t, svc, fixture.businessID, "order_placed")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx)
	svc.HandleEvent(ctx, fixture.businessID, "order.created", orderPayload(fixture))
	drain(t, svc)

	send := waitForSend(t, db, fixture.businessID, fixture.orderID.String())
	if send.Status != "failed" {
		t.Fatalf("want failed, got %q", send.Status)
	}
	if send.Error == "" {
		t.Fatal("the failure must say the customer has no email")
	}
	if sender.calls != 0 {
		t.Fatal("the provider must not be called without a recipient")
	}
	if count := deliveryUsageCount(t, db, fixture.businessID); count != 0 {
		t.Fatalf("an unsendable email was billed %d time(s)", count)
	}
}
