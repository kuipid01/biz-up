package emailstudio

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// TestAutomationSentCountIgnoresFailures pins the merchant-facing counter: a
// failed send (no recipient, rejected render) is history, not a delivery.
func TestAutomationSentCountIgnoresFailures(t *testing.T) {
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	ctx := context.Background()

	acceptedSender := &staticSender{id: "brevo-msg-counted"}
	svc := newStudioService(db, acceptedSender, true)
	publishedTemplate(t, svc, fixture.businessID, "order_placed")
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	svc.Start(runCtx)

	// One real send.
	svc.HandleEvent(runCtx, fixture.businessID, "order.created", orderPayload(fixture))
	drain(t, svc)
	if send := waitForSend(t, db, fixture.businessID, fixture.orderID.String()); send.Status != "accepted" {
		t.Fatalf("first send should be accepted, got %q", send.Status)
	}

	// One send that fails for want of a customer email.
	secondOrder := uuid.New()
	if err := db.Exec(`INSERT INTO orders (id, business_id, customer_id, order_number, currency, subtotal, total) VALUES (?, ?, ?, ?, 'NGN', 5000, 5000)`,
		secondOrder, fixture.businessID, fixture.customerID, "COUNT-"+secondOrder.String()[:8]).Error; err != nil {
		t.Fatalf("seed second order: %v", err)
	}
	if err := db.Exec(`UPDATE customers SET email = NULL WHERE id = ?`, fixture.customerID).Error; err != nil {
		t.Fatalf("clear customer email: %v", err)
	}
	svc.HandleEvent(runCtx, fixture.businessID, "order.created",
		map[string]any{"order": map[string]any{"id": secondOrder.String()}})
	drain(t, svc)
	if send := waitForSend(t, db, fixture.businessID, secondOrder.String()); send.Status != "failed" {
		t.Fatalf("second send should be failed, got %q", send.Status)
	}

	automations, err := svc.Automations(ctx, fixture.businessID)
	if err != nil {
		t.Fatalf("load automations: %v", err)
	}
	var orderPlaced *AutomationDTO
	for index := range automations {
		if automations[index].EventKey == "order_placed" {
			orderPlaced = &automations[index]
			break
		}
	}
	if orderPlaced == nil {
		t.Fatal("order_placed automation missing")
	}
	if orderPlaced.SentCount != 1 {
		t.Fatalf("sent count should ignore the failed send: got %d, want 1", orderPlaced.SentCount)
	}
	if orderPlaced.LastSentAt == nil {
		t.Fatal("last sent timestamp should come from the accepted send")
	}
}
