package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

// floatPtr returns a pointer to a test coordinate.
func floatPtr(value float64) *float64 { return &value }

// TestDeliveryLocationVisibleStates checks the privacy rule: exact location
// is shared only while the parcel is moving and is hidden after delivery.
func TestDeliveryLocationVisibleStates(t *testing.T) {
	for _, state := range []string{"assigned", "accepted", "arrived", "picked_up", "in_transit"} {
		if !DeliveryLocationVisible(state) {
			t.Fatalf("state %q must show rider location while in progress", state)
		}
	}
	for _, state := range []string{"unassigned", "delivered", "failed", "returned", "cancelled", ""} {
		if DeliveryLocationVisible(state) {
			t.Fatalf("state %q must hide rider location", state)
		}
	}
}

// TestTrackOrderTextHidesLocationAfterDelivery proves the composed tracking
// reply never carries coordinates or the rider phone once delivered, even
// when stale values sit in the context.
func TestTrackOrderTextHidesLocationAfterDelivery(t *testing.T) {
	now := time.Now().UTC()
	ctx := &OrderContext{
		ActiveOrder: &OrderSummary{ID: uuid.New(), OrderNumber: "ORD-1", PaymentStatus: "paid", OrderStatus: "completed", TotalMinor: 100},
		Delivery: DeliveryContext{
			Required: true, State: "delivered", RiderAssigned: true,
			RiderName: "Musa", RiderPhone: "+2348000000000",
			RiderLatitude: floatPtr(6.5), RiderLongitude: floatPtr(3.4), RiderLocationUpdatedAt: &now,
			DeliveredAt: &now, DeliveryProofRecorded: true,
		},
	}
	text := TrackOrderText(ctx)
	if strings.Contains(text, "6.500000") || strings.Contains(text, "Rider location") || strings.Contains(text, "Rider:") || strings.Contains(text, "+2348000000000") {
		t.Fatalf("delivered tracking must hide location and rider contact, got: %s", text)
	}
	if !strings.Contains(text, "delivered") {
		t.Fatalf("expected delivered wording, got: %s", text)
	}
}

// TestTrackOrderTextShowsLocationWhileMoving checks the in-progress reply
// includes the rider, the map link and the pickup fact.
func TestTrackOrderTextShowsLocationWhileMoving(t *testing.T) {
	now := time.Now().UTC()
	ctx := &OrderContext{
		ActiveOrder: &OrderSummary{ID: uuid.New(), OrderNumber: "ORD-2", PaymentStatus: "paid", OrderStatus: "processing", TotalMinor: 100},
		Delivery: DeliveryContext{
			Required: true, State: "in_transit", RiderAssigned: true,
			RiderName: "Musa", RiderPhone: "+2348000000000", RiderVehicleType: "motorbike", RiderVehiclePlate: "ABC-123",
			RiderLatitude: floatPtr(6.5), RiderLongitude: floatPtr(3.4), RiderLocationUpdatedAt: &now,
			PickupProofRecorded: true, PickedUpAt: &now,
		},
	}
	text := TrackOrderText(ctx)
	for _, want := range []string{"Musa", "+2348000000000", "query=6.500000,3.400000", "pickup photo", "ABC-123"} {
		if !strings.Contains(text, want) {
			t.Fatalf("in-transit tracking missing %q in: %s", want, text)
		}
	}
}

// TestAssistantTrackOrderActionSendsServerText proves a track_order decision
// sends the server-composed text and never the model's own reply text.
func TestAssistantTrackOrderActionSendsServerText(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	now := time.Now().UTC()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "where is my order?", ProviderMessageID: "wamid.track.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "Shop", Currency: "NGN"},
		activeCount:  1,
		orderContext: &OrderContext{
			ActiveOrder: &OrderSummary{ID: uuid.New(), OrderNumber: "ORD-9", PaymentStatus: "paid", OrderStatus: "processing", TotalMinor: 100},
			Delivery: DeliveryContext{
				Required: true, State: "in_transit", RiderAssigned: true, RiderName: "Musa",
			},
		},
	}
	_ = now
	provider := &fakeProvider{responses: []ai.Response{{
		Provider: "openai", Model: "gpt-4o-mini",
		JSON: mustJSON(t, assistantDecision{
			Action:    "track_order",
			ReplyText: "MODEL-TEXT: your order arrives tomorrow",
		}),
	}}}
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.track.1",
			"text":                "where is my order?",
		},
	})
	sink.Drain(ctx)

	if len(store.replies) != 1 {
		t.Fatalf("expected 1 reply, got %d", len(store.replies))
	}
	text := store.replies[0].Text
	if !strings.Contains(text, "ORD-9") || !strings.Contains(text, "Musa") || !strings.Contains(text, "on its way") {
		t.Fatalf("expected server tracking text, got: %s", text)
	}
	if strings.Contains(text, "MODEL-TEXT") {
		t.Fatalf("model text must not be sent for track_order, got: %s", text)
	}
}
