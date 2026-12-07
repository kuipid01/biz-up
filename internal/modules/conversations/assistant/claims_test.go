package assistant

import (
	"strings"
	"testing"
)

func TestUnverifiedReplyClaims(t *testing.T) {
	draft := DraftOrder{
		Items:         []DraftItem{{SKU: "TEE-BLK-L", Quantity: 1, UnitPriceMinor: 1500000}},
		SubtotalMinor: 1500000,
		TotalMinor:    1500000,
	}
	products := []StoreProduct{{
		Title:    "Classic Tee",
		Variants: []StoreVariant{{SKU: "TEE-BLK-L", PriceMinor: 1500000}},
	}}

	pending := &OrderContext{
		Draft:       draft,
		ActiveOrder: &OrderSummary{PaymentStatus: "pending", OrderStatus: "pending", TotalMinor: 1500000},
		Delivery:    DeliveryContext{State: "awaiting_address"},
	}
	paid := &OrderContext{
		Draft:       draft,
		ActiveOrder: &OrderSummary{PaymentStatus: "paid", OrderStatus: "completed", TotalMinor: 1500000},
		Delivery:    DeliveryContext{State: "delivered"},
	}
	withDeliveryFee := &OrderContext{
		Draft: DraftOrder{
			Items:            []DraftItem{{SKU: "TEE-BLK-L", Quantity: 1, UnitPriceMinor: 1500000}},
			SubtotalMinor:    1500000,
			ShippingFeeMinor: 20000,
			TotalMinor:       1520000,
		},
		Delivery: DeliveryContext{Required: true, FeeMinor: 20000, State: "awaiting_address"},
	}
	discounted := &OrderContext{
		Draft: DraftOrder{
			Items:         []DraftItem{{SKU: "TEE-BLK-L", Quantity: 1, UnitPriceMinor: 1500000, NegotiatedUnitMinor: 1350000}},
			SubtotalMinor: 1500000,
			DiscountMinor: 150000,
			TotalMinor:    1350000,
		},
		Delivery: DeliveryContext{State: "in_transit"},
	}

	cases := []struct {
		name     string
		text     string
		orderCtx *OrderContext
		want     bool
	}{
		{"catalogue price is allowed", "The Classic Tee is NGN 15,000.00.", pending, false},
		{"item quantity is not money", "You can take 2 for NGN 15,000.00 each.", pending, false},
		{"invented price is blocked", "I can do it for NGN 9,000.00.", pending, true},
		{"free delivery claim is blocked", "Delivery is free for you.", withDeliveryFee, true},
		{"discount percent without an offer", "I'll take 10% off that for you.", pending, true},
		{"discount percent matching an offer", "That is 10% off the listed price.", discounted, false},
		{"payment confirmed while pending", "Your payment has been confirmed.", pending, true},
		{"payment confirmed while paid", "Your payment has been confirmed.", paid, false},
		{"order paid while pending", "Your order is paid.", pending, true},
		{"negated payment claim", "Your order is not paid yet.", pending, false},
		{"shipped without a shipment", "Your order has shipped.", pending, true},
		{"cod paid on delivery", "It is paid on delivery.", pending, false},
		{"shipping option is not a claim", "We can have it shipped to you.", pending, false},
		{"future shipping promise is blocked", "It will be shipped tomorrow.", pending, true},
		{"shipped with tracking state", "Your order is out for delivery.", discounted, false},
		{"delivered while delivered", "Your order was delivered.", paid, false},
		{"delivered while in transit", "Your order was delivered.", discounted, true},
		{"confirmed without an order", "Your order is confirmed.", nil, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issues := unverifiedReplyClaims(tc.text, tc.orderCtx, products, "NGN")
			if tc.want && len(issues) == 0 {
				t.Fatalf("expected a blocked claim for %q", tc.text)
			}
			if !tc.want && len(issues) != 0 {
				t.Fatalf("unexpected blocked claim for %q: %v", tc.text, issues)
			}
			if !tc.want {
				return
			}
			for _, issue := range issues {
				if strings.TrimSpace(issue) == "" {
					t.Fatal("blocked claim reason must not be empty")
				}
			}
		})
	}
}
