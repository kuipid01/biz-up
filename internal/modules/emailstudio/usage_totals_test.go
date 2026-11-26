package emailstudio

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestUsageTotalsCountOnlyAcceptedSends pins the Overview and Usage numbers:
// a failed send is not "sent", a dry run never left the server, and only
// settled charges are spend.
func TestUsageTotalsCountOnlyAcceptedSends(t *testing.T) {
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	ctx := context.Background()
	repo := NewRepository(db)

	accepted := newStudioService(db, &staticSender{id: "brevo-msg-totals"}, true)
	publishedTemplate(t, accepted, fixture.businessID, "order_placed")
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	accepted.Start(runCtx)

	// 1. Accepted.
	accepted.HandleEvent(runCtx, fixture.businessID, "order.created", orderPayload(fixture))
	drain(t, accepted)
	if send := waitForSend(t, db, fixture.businessID, fixture.orderID.String()); send.Status != "accepted" {
		t.Fatalf("first send should be accepted, got %q", send.Status)
	}

	// 2. Failed: same workspace, second order, customer without an email.
	failedOrder := uuid.New()
	if err := db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total) VALUES (?, ?, ?, ?, 'NGN', 5000, 5000)`,
		failedOrder, fixture.businessID, fixture.customerID, "TOTALS-"+failedOrder.String()[:8]).Error; err != nil {
		t.Fatalf("seed failed order: %v", err)
	}
	if err := db.Exec(`UPDATE customers SET email = NULL WHERE id = ?`, fixture.customerID).Error; err != nil {
		t.Fatalf("clear customer email: %v", err)
	}
	accepted.HandleEvent(runCtx, fixture.businessID, "order.created",
		map[string]any{"order": map[string]any{"id": failedOrder.String()}})
	drain(t, accepted)
	if send := waitForSend(t, db, fixture.businessID, failedOrder.String()); send.Status != "failed" {
		t.Fatalf("second send should be failed, got %q", send.Status)
	}

	// 3. Dry run: a service that is not live records the send without sending.
	dryOrder := uuid.New()
	if err := db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total) VALUES (?, ?, ?, ?, 'NGN', 5000, 5000)`,
		dryOrder, fixture.businessID, fixture.customerID, "TOTALS-"+dryOrder.String()[:8]).Error; err != nil {
		t.Fatalf("seed dry-run order: %v", err)
	}
	if err := db.Exec(`UPDATE customers SET email = ? WHERE id = ?`, fixture.email, fixture.customerID).Error; err != nil {
		t.Fatalf("restore customer email: %v", err)
	}
	dry := newStudioService(db, &staticSender{id: "never-used"}, false)
	dry.Start(runCtx)
	dry.HandleEvent(runCtx, fixture.businessID, "order.created",
		map[string]any{"order": map[string]any{"id": dryOrder.String()}})
	drain(t, dry)
	if send := waitForSend(t, db, fixture.businessID, dryOrder.String()); send.Status != "dry_run" {
		t.Fatalf("third send should be a dry run, got %q", send.Status)
	}

	// A settled charge counts as spend; a reversed one does not.
	seed := func(status, reference string) {
		t.Helper()
		if err := db.Exec(`INSERT INTO usage_events
			(id, business_id, service_key, provider, provider_reference, quantity, unit,
			 provider_cost_minor, provider_currency, fx_rate_nanos, provider_cost_ngn_minor,
			 bizup_fee_minor, merchant_charge_minor, settlement_method, status,
			 idempotency_key, related_entity_type, related_entity_id, occurred_at)
			VALUES (?, ?, 'email_delivery', 'brevo', ?, 1, 'email', 0, 'NGN', 1000000000, 0,
			 200, 200, 'wallet', ?, ?, 'email_delivery', ?, now())`,
			uuid.New(), fixture.businessID, reference, status, "seed_"+reference, reference).Error; err != nil {
			t.Fatalf("seed usage event %s: %v", status, err)
		}
	}
	seed("settled", "settled-ref")
	seed("reversed", "reversed-ref")

	totals, err := repo.UsageTotals(ctx, fixture.businessID, time.Now().UTC().Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("load usage totals: %v", err)
	}
	if totals.Sent != 1 {
		t.Fatalf("sent should count only the accepted email: got %d, want 1", totals.Sent)
	}
	if totals.Accepted != 1 {
		t.Fatalf("accepted: got %d, want 1", totals.Accepted)
	}
	if totals.Failed != 1 {
		t.Fatalf("failed: got %d, want 1", totals.Failed)
	}
	// Two settled charges of 200 count (the accepted send's real billing plus
	// the seeded one); the reversed 200 must not be added on top.
	const wantSpend = 400
	if totals.SpendMinor != wantSpend {
		t.Fatalf("spend should ignore the reversed charge: got %d, want %d", totals.SpendMinor, wantSpend)
	}
}
