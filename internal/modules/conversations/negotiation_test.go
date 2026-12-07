package conversations

import (
	"testing"
	"time"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
)

func TestDraftRecalculateUsesNegotiatedPrice(t *testing.T) {
	draft := assistant.DraftOrder{
		Items: []assistant.DraftItem{
			{SKU: "A", Quantity: 2, UnitPriceMinor: 10000, NegotiatedUnitMinor: 9000},
			{SKU: "B", Quantity: 1, UnitPriceMinor: 5000},
		},
		ShippingFeeMinor: 1000,
	}
	draft.Recalculate("NGN")

	if draft.SubtotalMinor != 25000 {
		t.Fatalf("subtotal = %d, want 25000", draft.SubtotalMinor)
	}
	if draft.DiscountMinor != 2000 {
		t.Fatalf("discount = %d, want 2000", draft.DiscountMinor)
	}
	if draft.TotalMinor != 24000 {
		t.Fatalf("total = %d, want 24000", draft.TotalMinor)
	}
}

func TestExpireNegotiatedOffersOnlyDropsLapsedLines(t *testing.T) {
	now := time.Now().UTC()
	future := now.Add(5 * time.Minute)
	past := now.Add(-time.Minute)
	draft := assistant.DraftOrder{
		Items: []assistant.DraftItem{
			{SKU: "A", Title: "Lapsed", Quantity: 1, UnitPriceMinor: 10000, NegotiatedUnitMinor: 8000, OfferID: "offer-a", OfferExpiresAt: &past},
			{SKU: "B", Title: "Live", Quantity: 1, UnitPriceMinor: 10000, NegotiatedUnitMinor: 9000, OfferID: "offer-b", OfferExpiresAt: &future},
		},
	}

	expired := expireNegotiatedOffers(&draft, now)
	if len(expired) != 1 || expired[0] != "Lapsed" {
		t.Fatalf("expired = %v, want [Lapsed]", expired)
	}
	if draft.Items[0].NegotiatedUnitMinor != 0 || draft.Items[0].OfferID != "" || draft.Items[0].OfferExpiresAt != nil {
		t.Fatalf("lapsed line was not reset: %+v", draft.Items[0])
	}
	if draft.Items[1].NegotiatedUnitMinor != 9000 || draft.Items[1].OfferID != "offer-b" {
		t.Fatalf("live offer was dropped: %+v", draft.Items[1])
	}

	draft.Recalculate("NGN")
	if draft.DiscountMinor != 1000 {
		t.Fatalf("discount = %d, want 1000", draft.DiscountMinor)
	}
}

func TestCarryNegotiationKeepsOfferAcrossCartEdit(t *testing.T) {
	now := time.Now().UTC()
	future := now.Add(5 * time.Minute)
	expiredAt := now.Add(-time.Minute)
	previous := []assistant.DraftItem{
		{SKU: "A", Quantity: 1, UnitPriceMinor: 10000, NegotiatedUnitMinor: 9000, OfferID: "offer-a", OfferExpiresAt: &future},
		{SKU: "B", Quantity: 1, UnitPriceMinor: 5000, NegotiatedUnitMinor: 4000, OfferID: "offer-b", OfferExpiresAt: &expiredAt},
	}
	next := []assistant.DraftItem{
		{SKU: "a", Quantity: 3, UnitPriceMinor: 10000},
		{SKU: "B", Quantity: 1, UnitPriceMinor: 5000},
		{SKU: "C", Quantity: 1, UnitPriceMinor: 7000},
	}

	carried := carryNegotiation(previous, next, now)
	if carried[0].NegotiatedUnitMinor != 9000 || carried[0].OfferID != "offer-a" {
		t.Fatalf("valid offer was not carried: %+v", carried[0])
	}
	if carried[1].NegotiatedUnitMinor != 0 || carried[1].OfferID != "" {
		t.Fatalf("expired offer was carried: %+v", carried[1])
	}
	if carried[2].NegotiatedUnitMinor != 0 {
		t.Fatalf("new line picked up an offer: %+v", carried[2])
	}
}
