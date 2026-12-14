package conversations

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/deliveries"
)

// TestOrderTokenRoundTrip proves a minted order link verifies and returns
// the business and order it names.
func TestOrderTokenRoundTrip(t *testing.T) {
	bizID, orderID := uuid.New(), uuid.New()
	svc := &Service{now: time.Now, orderLinkSecret: "test-secret-for-order-links", publicWebURL: "https://shop.example"}
	link := svc.orderPageURL(bizID, orderID)
	if !strings.HasPrefix(link, "https://shop.example/order/v1.") {
		t.Fatalf("link = %q", link)
	}
	token := strings.TrimPrefix(link, "https://shop.example/order/")
	gotBiz, gotOrder, err := svc.parseOrderToken(token)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if gotBiz != bizID || gotOrder != orderID {
		t.Fatalf("token names %s/%s, want %s/%s", gotBiz, gotOrder, bizID, orderID)
	}
}

// TestOrderTokenRejectsTamperAndExpiry proves a changed link and an expired
// link are refused, so a guessed or altered URL cannot open an order page.
func TestOrderTokenRejectsTamperAndExpiry(t *testing.T) {
	bizID, orderID := uuid.New(), uuid.New()
	now := time.Now()
	svc := &Service{now: func() time.Time { return now }, orderLinkSecret: "test-secret-for-order-links"}
	link := svc.orderPageURL(bizID, orderID)
	token := strings.TrimPrefix(link, "/order/")
	tampered := token[:len(token)-1]
	if strings.HasSuffix(tampered, "0") {
		tampered += "1"
	} else {
		tampered += "0"
	}
	if _, _, err := svc.parseOrderToken(tampered); err == nil {
		t.Fatal("tampered token must be refused")
	}
	later := &Service{now: func() time.Time { return now.Add(31 * 24 * time.Hour) }, orderLinkSecret: "test-secret-for-order-links"}
	if _, _, err := later.parseOrderToken(token); err == nil {
		t.Fatal("expired token must be refused")
	}
}

// TestPublicOrderDeliveryLocationGating proves the exact rider location is
// exposed only while the parcel is moving toward the customer (picked up or
// in transit), rider contact only while the job is live, and neither after
// delivery. No rider home address field exists to leak.
func TestPublicOrderDeliveryLocationGating(t *testing.T) {
	lat, lng := 6.5244, 3.3792
	base := &deliveries.Delivery{
		Status: deliveries.StatusInTransit, City: "Lagos",
		RiderName: "Musa", RiderPhone: "+2348000000000",
		RiderVehicleType: "motorbike", RiderVehiclePlate: "ABC-123",
		CurrentLatitude: &lat, CurrentLongitude: &lng,
	}
	moving := publicOrderDelivery(base)
	if moving.Latitude == nil || moving.Longitude == nil || moving.RiderName != "Musa" || moving.RiderPhone == "" {
		t.Fatalf("in-transit view must carry location and rider contact: %#v", moving)
	}

	done := publicOrderDelivery(&deliveries.Delivery{
		Status: deliveries.StatusDelivered, City: "Lagos",
		RiderName: "Musa", RiderPhone: "+2348000000000",
		CurrentLatitude: &lat, CurrentLongitude: &lng,
	})
	if done.Latitude != nil || done.Longitude != nil || done.RiderName != "" || done.RiderPhone != "" {
		t.Fatalf("delivered view must hide location and rider contact: %#v", done)
	}

	assigned := publicOrderDelivery(&deliveries.Delivery{
		Status: deliveries.StatusAssigned, RiderName: "Musa", RiderPhone: "+2348000000000",
		CurrentLatitude: &lat, CurrentLongitude: &lng,
	})
	if assigned.Latitude != nil || assigned.RiderName == "" {
		t.Fatalf("assigned view hides exact location but shows rider: %#v", assigned)
	}
}
