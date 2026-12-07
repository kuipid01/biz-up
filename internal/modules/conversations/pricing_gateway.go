package conversations

import (
	"context"
	"time"

	"github.com/google/uuid"

	pricingservice "github.com/kuipid01/bizup/internal/modules/pricing/service"
)

// PriceQuote is the server-resolved price and concession room for one variant.
// MaxDiscountBPS is the effective room after every policy level has been
// intersected, not the raw policy value.
type PriceQuote struct {
	Currency            string
	ReferenceMinor      int64
	MinimumAllowedMinor int64
	MaximumAllowedMinor int64
	MaxDiscountBPS      int
	NegotiationEnabled  bool
	RequiresReview      bool
}

// PriceOffer is one validated, time-boxed price the customer may accept.
type PriceOffer struct {
	ID                  string
	AmountMinor         int64
	ReferenceMinor      int64
	MinimumAllowedMinor int64
	ExpiresAt           time.Time
}

// PricingGateway exposes the pricing module to the conversation flow. The
// assistant never computes a price itself; it proposes an amount and this
// gateway returns what the store actually permits.
type PricingGateway interface {
	Quote(ctx context.Context, businessID, customerID, variantID uuid.UUID) (*PriceQuote, error)
	CreateOffer(ctx context.Context, businessID, customerID, variantID uuid.UUID, suggestion *int64) (*PriceOffer, error)
}

type pricingGateway struct {
	service *pricingservice.Service
}

// NewPricingGateway adapts the pricing service for conversational negotiation.
func NewPricingGateway(service *pricingservice.Service) PricingGateway {
	if service == nil {
		return nil
	}
	return &pricingGateway{service: service}
}

func (g *pricingGateway) Quote(ctx context.Context, businessID, customerID, variantID uuid.UUID) (*PriceQuote, error) {
	quote, err := g.service.Quote(ctx, businessID, customerID, variantID)
	if err != nil {
		return nil, err
	}
	bps := 0
	if quote.ReferencePrice > 0 && quote.MinimumAllowed < quote.ReferencePrice {
		bps = int((quote.ReferencePrice - quote.MinimumAllowed) * 10000 / quote.ReferencePrice)
	}
	return &PriceQuote{
		Currency:            quote.Currency,
		ReferenceMinor:      quote.ReferencePrice,
		MinimumAllowedMinor: quote.MinimumAllowed,
		MaximumAllowedMinor: quote.MaximumAllowed,
		MaxDiscountBPS:      bps,
		NegotiationEnabled:  quote.NegotiationEnabled,
		RequiresReview:      quote.RequiresReview,
	}, nil
}

func (g *pricingGateway) CreateOffer(ctx context.Context, businessID, customerID, variantID uuid.UUID, suggestion *int64) (*PriceOffer, error) {
	offer, _, err := g.service.CreateValidatedOffer(ctx, businessID, customerID, variantID, suggestion)
	if err != nil {
		return nil, err
	}
	if offer == nil {
		return nil, nil
	}
	return &PriceOffer{
		ID:                  offer.ID.String(),
		AmountMinor:         offer.AmountMinor,
		ReferenceMinor:      offer.ReferencePriceMinor,
		MinimumAllowedMinor: offer.MinimumAllowedMinor,
		ExpiresAt:           offer.ExpiresAt,
	}, nil
}
