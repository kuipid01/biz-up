package conversations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
)

// negotiate prices one cart line at the customer's (or model's) suggested
// amount. The suggestion is untrusted: the pricing module intersects every
// policy level and returns the amount the store will actually accept. The
// customer only ever sees the number this function writes.
func (s *Service) negotiate(ctx context.Context, req assistant.NegotiateRequest) (*assistant.NegotiateResult, error) {
	conv, err := s.repo.GetConversationByID(ctx, req.BusinessID, req.ConversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, fmt.Errorf("conversation not found")
	}

	draft := decodeDraftOrder(conv.DraftOrder)
	currency := s.businessCurrency(ctx, req.BusinessID)
	if currency == "" {
		currency = draft.Currency
	}
	draft.Recalculate(currency)

	if s.pricing == nil || conv.CustomerID == nil {
		return &assistant.NegotiateResult{
			Context:        s.buildOrderContext(ctx, conv, draft),
			Message:        "I can't adjust prices in this chat. Let me connect you with the store owner.",
			Handover:       true,
			HandoverReason: "Price negotiation needs a linked customer and a configured pricing policy.",
		}, nil
	}

	index := cartLineIndex(draft, req.SKU)
	if index < 0 {
		return &assistant.NegotiateResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: "I can only negotiate items that are already in your cart. Add it first and I'll see what I can do.",
		}, nil
	}
	item := draft.Items[index]

	quote, err := s.pricing.Quote(ctx, req.BusinessID, *conv.CustomerID, item.VariantID)
	if err != nil || quote == nil {
		return &assistant.NegotiateResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: fmt.Sprintf("%s is %s and I can't change that price right now. Would you like to keep it?",
				item.Title, assistant.FormatMoney(item.UnitPriceMinor, currency)),
		}, nil
	}
	if quote.RequiresReview {
		return &assistant.NegotiateResult{
			Context:        s.buildOrderContext(ctx, conv, draft),
			Message:        "That price needs the store owner's approval. Let me connect you with them.",
			Handover:       true,
			HandoverReason: "Requested price is above the business pricing ceiling for " + item.SKU,
		}, nil
	}
	if !quote.NegotiationEnabled {
		return &assistant.NegotiateResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: fmt.Sprintf("%s is fixed at %s, so I can't discount it.",
				item.Title, assistant.FormatMoney(item.UnitPriceMinor, currency)),
		}, nil
	}
	if quote.MinimumAllowedMinor >= item.UnitPriceMinor {
		return &assistant.NegotiateResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: fmt.Sprintf("%s is already at its best price: %s.",
				item.Title, assistant.FormatMoney(item.UnitPriceMinor, currency)),
		}, nil
	}

	// Clamp the proposal into the permitted range. An ask below the floor
	// becomes a counter-offer at the floor; an ask at or above the list price
	// needs no offer at all.
	suggestion := quote.MinimumAllowedMinor
	if req.AmountMinor != nil && *req.AmountMinor > 0 {
		suggestion = *req.AmountMinor
	}
	if suggestion < quote.MinimumAllowedMinor {
		suggestion = quote.MinimumAllowedMinor
	}
	if suggestion >= item.UnitPriceMinor {
		return &assistant.NegotiateResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: fmt.Sprintf("%s is already at %s, which is the listed price.",
				item.Title, assistant.FormatMoney(item.UnitPriceMinor, currency)),
		}, nil
	}

	offer, err := s.pricing.CreateOffer(ctx, req.BusinessID, *conv.CustomerID, item.VariantID, &suggestion)
	if err != nil {
		return nil, fmt.Errorf("create validated price offer: %w", err)
	}
	if offer == nil {
		return &assistant.NegotiateResult{
			Context:        s.buildOrderContext(ctx, conv, draft),
			Message:        "That price needs the store owner's approval. Let me connect you with them.",
			Handover:       true,
			HandoverReason: "Pricing review required for " + item.SKU,
		}, nil
	}

	expires := offer.ExpiresAt
	draft.Items[index].NegotiatedUnitMinor = offer.AmountMinor
	draft.Items[index].OfferID = offer.ID
	draft.Items[index].OfferExpiresAt = &expires
	draft.Recalculate(currency)

	repo, ok := s.checkoutRepository()
	if !ok {
		return nil, fmt.Errorf("conversation repository does not support draft orders")
	}
	if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
		return nil, err
	}

	message := fmt.Sprintf("I can do %s for %s (normally %s). This price is held for %d minutes.\n\n%s",
		assistant.FormatMoney(offer.AmountMinor, currency),
		item.Title,
		assistant.FormatMoney(item.UnitPriceMinor, currency),
		offerMinutes(expires, s.now().UTC()),
		assistant.CartSummaryText(draft, currency))

	return &assistant.NegotiateResult{
		Context: s.buildOrderContext(ctx, conv, draft),
		Message: message,
	}, nil
}

// pricingContext resolves the concession room for every cart line so the model
// can propose a discount inside the store's policy instead of inventing one.
func (s *Service) pricingContext(ctx context.Context, conv *Conversation, draft assistant.DraftOrder) assistant.PricingContext {
	out := assistant.PricingContext{}
	if s.pricing == nil || conv.CustomerID == nil {
		return out
	}
	for _, item := range draft.Items {
		quote, err := s.pricing.Quote(ctx, conv.BusinessID, *conv.CustomerID, item.VariantID)
		if err != nil || quote == nil {
			continue
		}
		out.Lines = append(out.Lines, assistant.PricingLine{
			SKU:                item.SKU,
			ReferenceMinor:     quote.ReferenceMinor,
			FloorMinor:         quote.MinimumAllowedMinor,
			MaxDiscountBPS:     quote.MaxDiscountBPS,
			NegotiationEnabled: quote.NegotiationEnabled,
			RequiresReview:     quote.RequiresReview,
		})
	}
	return out
}

// expireNegotiatedOffers resets lines whose validated offer has lapsed and
// returns their titles so checkout can tell the customer the price changed.
func expireNegotiatedOffers(draft *assistant.DraftOrder, now time.Time) []string {
	var expired []string
	for i := range draft.Items {
		item := &draft.Items[i]
		if item.OfferID == "" {
			continue
		}
		if item.OfferExpiresAt != nil && item.OfferExpiresAt.After(now) {
			continue
		}
		expired = append(expired, item.Title)
		item.NegotiatedUnitMinor = 0
		item.OfferID = ""
		item.OfferExpiresAt = nil
	}
	return expired
}

// carryNegotiation keeps a still-valid negotiated price when the cart is
// rewritten, as long as the SKU and its list price are unchanged.
func carryNegotiation(previous, next []assistant.DraftItem, now time.Time) []assistant.DraftItem {
	bySKU := make(map[string]assistant.DraftItem, len(previous))
	for _, item := range previous {
		bySKU[strings.ToLower(strings.TrimSpace(item.SKU))] = item
	}
	for i := range next {
		prior, ok := bySKU[strings.ToLower(strings.TrimSpace(next[i].SKU))]
		if !ok || prior.NegotiatedUnitMinor <= 0 || prior.OfferExpiresAt == nil {
			continue
		}
		if !prior.OfferExpiresAt.After(now) || prior.UnitPriceMinor != next[i].UnitPriceMinor {
			continue
		}
		next[i].NegotiatedUnitMinor = prior.NegotiatedUnitMinor
		next[i].OfferID = prior.OfferID
		next[i].OfferExpiresAt = prior.OfferExpiresAt
	}
	return next
}

func cartLineIndex(draft assistant.DraftOrder, sku string) int {
	target := strings.ToLower(strings.TrimSpace(sku))
	if target == "" {
		return -1
	}
	for i := range draft.Items {
		if strings.ToLower(strings.TrimSpace(draft.Items[i].SKU)) == target {
			return i
		}
	}
	return -1
}

func offerMinutes(expires, now time.Time) int {
	minutes := int(expires.Sub(now).Minutes())
	if minutes < 1 {
		return 1
	}
	return minutes
}
