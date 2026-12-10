package deliveryhub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// CheckoutQuote is the customer-facing result of the same pure engine the
// merchant tests. It carries either a usable price or a typed failure with a
// sentence and buttons to offer.
type CheckoutQuote struct {
	OK             bool           `json:"ok"`
	Method         Method         `json:"method,omitempty"`
	FeeMinor       int64          `json:"fee_minor"`
	Currency       string         `json:"currency"`
	DistanceKM     float64        `json:"distance_km"`
	DistanceMethod string         `json:"distance_method,omitempty"`
	Zone           *ZoneRef       `json:"zone,omitempty"`
	ETAMinutes     *int           `json:"eta_minutes,omitempty"`
	ExpiresAt      time.Time      `json:"expires_at,omitempty"`
	Breakdown      []Line         `json:"breakdown,omitempty"`
	Applied        []string       `json:"applied,omitempty"`
	Code           ErrorCode      `json:"code,omitempty"`
	MessageData    map[string]any `json:"message_data,omitempty"`
	Suggestions    []string       `json:"suggestions,omitempty"`
	Message        string         `json:"message,omitempty"`
	InputsHash     string         `json:"inputs_hash,omitempty"`
	Provider       string         `json:"provider,omitempty"`
	ProviderName   string         `json:"provider_name,omitempty"`
}

// CheckoutOptions tells the customer page which fulfillment choices the store
// offers before any address is chosen.
type CheckoutOptions struct {
	Mode            Mode   `json:"mode"`
	BusinessName    string `json:"business_name"`
	Currency        string `json:"currency"`
	DeliveryAllowed bool   `json:"delivery_allowed"`
	PickupAllowed   bool   `json:"pickup_allowed"`
	Status          Status `json:"status"`
}

func (s *Service) Options(ctx context.Context, businessID uuid.UUID) (*CheckoutOptions, error) {
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return &CheckoutOptions{
		Mode:            hub.Mode,
		BusinessName:    hub.BusinessName,
		Currency:        hub.Currency,
		DeliveryAllowed: hub.Mode != ModePickupOnly,
		PickupAllowed:   hub.Mode != ModeDeliveryOnly,
		Status:          hub.Status,
	}, nil
}

// CheckoutQuote prices one destination for the customer. It never forces the
// store live: a store that is paused or not set up returns a typed failure.
func (s *Service) CheckoutQuote(ctx context.Context, businessID uuid.UUID, destination Point, subtotalMinor int64) (*CheckoutQuote, error) {
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if subtotalMinor <= 0 {
		subtotalMinor = defaultPreviewSubtotal
	}
	currency := hub.Currency
	quote, failure, handled := s.providerCheckoutQuote(ctx, businessID, hub, destination, subtotalMinor)
	if !handled {
		store := storeFromHub(hub, false)
		quote, failure = GetDeliveryQuote(store, destination, Cart{SubtotalMinor: subtotalMinor, Currency: currency}, time.Now())
	}
	if failure != nil {
		return &CheckoutQuote{
			OK:          false,
			Currency:    currency,
			Code:        failure.Code,
			MessageData: failure.MessageData,
			Suggestions: failure.Suggestions,
			Message:     customerMessage(hub, failure),
		}, nil
	}
	return &CheckoutQuote{
		OK:             true,
		Method:         quote.Method,
		FeeMinor:       quote.FeeMinor,
		Currency:       quote.Currency,
		DistanceKM:     quote.DistanceKM,
		DistanceMethod: quote.DistanceMethod,
		Zone:           quote.Zone,
		ETAMinutes:     quote.ETAMinutes,
		ExpiresAt:      quote.ExpiresAt,
		Breakdown:      quote.Breakdown,
		Applied:        quote.Applied,
		InputsHash:     quote.InputsHash,
		Provider:       quote.Provider,
		ProviderName:   quote.ProviderName,
	}, nil
}

// PickupQuote is the zero-fee result when the customer chooses to collect.
func PickupQuote(currency string) *CheckoutQuote {
	return &CheckoutQuote{
		OK:       true,
		Method:   "pickup",
		FeeMinor: 0,
		Currency: currency,
		Message:  "Pickup is free. Collect your order from the store.",
	}
}

func customerMessage(hub *HubView, failure *QuoteError) string {
	store := strings.TrimSpace(hub.BusinessName)
	if store == "" {
		store = "This store"
	}
	data := failure.MessageData
	switch failure.Code {
	case CodeOutOfRange:
		return fmt.Sprintf("%s delivers up to %s. This address is %s away.",
			store, formatKMValue(data, "max_km"), formatKMValue(data, "distance_km"))
	case CodeBelowMinimum:
		min := moneyValue(data, "minimum_minor", hub.Currency)
		gap := moneyValue(data, "gap_minor", hub.Currency)
		return fmt.Sprintf("Delivery starts at %s for this store. Add %s more to continue.", min, gap)
	case CodeStoreClosed:
		return fmt.Sprintf("%s is closed now. It opens %s. You can pick up instead.",
			store, formatStringValue(data, "next_open_label"))
	case CodeNoStoreLocation:
		return "This store hasn't finished setting up delivery."
	case CodeDeliveryOff:
		return "This store is not taking delivery orders right now."
	case CodeProviderFailed:
		return "We couldn't get a rider quote right now."
	case CodeInvalidAddress:
		return "We couldn't read that location."
	default:
		return "We couldn't price delivery for this address."
	}
}

func formatKMValue(data map[string]any, key string) string {
	value, ok := data[key]
	if !ok {
		return "an unknown distance"
	}
	switch typed := value.(type) {
	case float64:
		return fmt.Sprintf("%.1f km", typed)
	case int:
		return fmt.Sprintf("%d km", typed)
	case int64:
		return fmt.Sprintf("%d km", typed)
	default:
		return fmt.Sprintf("%v km", typed)
	}
}

func formatStringValue(data map[string]any, key string) string {
	if value, ok := data[key].(string); ok && value != "" {
		return value
	}
	return "soon"
}

func moneyValue(data map[string]any, key, currency string) string {
	value, ok := data[key]
	if !ok {
		return FormatMoney(0, currency)
	}
	switch typed := value.(type) {
	case float64:
		return FormatMoney(int64(typed), currency)
	case int64:
		return FormatMoney(typed, currency)
	case int:
		return FormatMoney(int64(typed), currency)
	default:
		return FormatMoney(0, currency)
	}
}

// StaleQuoteError means the customer tried to pay a quote that expired or no
// longer matches the store's prices. Fresh is the quote to confirm next.
type StaleQuoteError struct {
	Reason string
	Fresh  *CheckoutQuote
}

func (e *StaleQuoteError) Error() string { return "stale delivery quote: " + e.Reason }

func checkoutQuoteFromQuote(quote Quote, currency string) *CheckoutQuote {
	return &CheckoutQuote{
		OK:             true,
		Method:         quote.Method,
		FeeMinor:       quote.FeeMinor,
		Currency:       quote.Currency,
		DistanceKM:     quote.DistanceKM,
		DistanceMethod: quote.DistanceMethod,
		Zone:           quote.Zone,
		ETAMinutes:     quote.ETAMinutes,
		ExpiresAt:      quote.ExpiresAt,
		Breakdown:      quote.Breakdown,
		Applied:        quote.Applied,
		InputsHash:     quote.InputsHash,
		Provider:       quote.Provider,
		ProviderName:   quote.ProviderName,
	}
}

// OfferCheckoutQuote stores the page's quote so a later payment can reuse it.
// A changed price supersedes the previous offer.
func (s *Service) OfferCheckoutQuote(ctx context.Context, businessID uuid.UUID, destination Point, subtotalMinor int64) (*CheckoutQuote, error) {
	quote, err := s.CheckoutQuote(ctx, businessID, destination, subtotalMinor)
	if err != nil || quote == nil || !quote.OK || quote.InputsHash == "" {
		return quote, err
	}
	if err := s.repo.ExpireQuotes(ctx, businessID); err != nil {
		return nil, err
	}
	live, err := s.repo.LiveOfferedQuote(ctx, businessID, quote.InputsHash)
	if err != nil {
		return nil, err
	}
	if live != nil {
		return quote, nil
	}
	contextKey := fmt.Sprintf("%.4f,%.4f", destination.Lat, destination.Lng)
	if err := s.repo.SupersedeOfferedQuotesForContext(ctx, businessID, contextKey); err != nil {
		return nil, err
	}
	breakdown, _ := json.Marshal(quote.Breakdown)
	applied, _ := json.Marshal(quote.Applied)
	zoneID := uuid.Nil
	if quote.Zone != nil {
		if parsed, err := uuid.Parse(quote.Zone.ID); err == nil {
			zoneID = parsed
		}
	}
	record := &QuoteRecord{
		BusinessID: businessID, Method: quote.Method, FeeMinor: quote.FeeMinor,
		Currency: quote.Currency, DistanceKM: quote.DistanceKM, Status: "offered",
		Breakdown: models.JSONB(breakdown), Applied: models.JSONB(applied),
		InputsHash: quote.InputsHash, ExpiresAt: quote.ExpiresAt,
		Provider: quote.Provider, ContextKey: contextKey,
	}
	if zoneID != uuid.Nil {
		record.ZoneID = &zoneID
	}
	if err := s.repo.CreateQuote(ctx, record); err != nil {
		return nil, err
	}
	return quote, nil
}

// AcceptCheckoutQuote prices the destination again, then accepts the stored
// quote that matches quoteHash. A changed or expired quote is refused with the
// fresh quote attached, so the customer can confirm the new fee.
func (s *Service) AcceptCheckoutQuote(ctx context.Context, businessID, orderID uuid.UUID, addressID *uuid.UUID, destination Point, subtotalMinor int64, quoteHash string) (*QuoteRecord, error) {
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if subtotalMinor <= 0 {
		subtotalMinor = defaultPreviewSubtotal
	}
	quote, failure, handled := s.providerCheckoutQuote(ctx, businessID, hub, destination, subtotalMinor)
	if !handled {
		store := storeFromHub(hub, false)
		quote, failure = GetDeliveryQuote(store, destination, Cart{SubtotalMinor: subtotalMinor, Currency: hub.Currency}, time.Now())
	}
	if failure != nil {
		return nil, apperrors.Invalid(fmt.Errorf("%s", customerMessage(hub, failure)))
	}
	fresh := checkoutQuoteFromQuote(quote, hub.Currency)
	if err := s.repo.ExpireQuotes(ctx, businessID); err != nil {
		return nil, err
	}

	// Without a hash the caller accepts the current price. The order is new,
	// so there is nothing stale to compare.
	if quoteHash == "" {
		record, err := s.storeAcceptedQuote(ctx, businessID, orderID, addressID, quote)
		if err != nil {
			return nil, err
		}
		return record, nil
	}

	if quoteHash != quote.InputsHash {
		if err := s.repo.SupersedeOfferedQuotes(ctx, businessID, orderID); err != nil {
			return nil, err
		}
		if err := s.repo.CreateQuote(ctx, s.quoteRecord(businessID, orderID, addressID, quote, "offered")); err != nil {
			return nil, err
		}
		return nil, &StaleQuoteError{Reason: "fee_changed", Fresh: fresh}
	}

	offered, err := s.repo.LiveOfferedQuote(ctx, businessID, quoteHash)
	if err != nil {
		return nil, err
	}
	if offered != nil {
		if err := s.repo.AttachOfferedQuote(ctx, businessID, orderID, offered.ID); err != nil {
			return nil, err
		}
		offered.OrderID = &orderID
		offered.AddressID = addressID
		offered.Status = "accepted"
		return offered, nil
	}
	live, err := s.repo.LiveQuoteForOrder(ctx, businessID, orderID, quoteHash)
	if err != nil {
		return nil, err
	}
	if live != nil {
		if err := s.repo.AcceptQuoteRecord(ctx, businessID, orderID, live.ID); err != nil {
			return nil, err
		}
		return live, nil
	}
	expired, err := s.repo.ExpiredQuoteForOrder(ctx, businessID, orderID, quoteHash)
	if err != nil {
		return nil, err
	}
	if expired {
		if err := s.repo.CreateQuote(ctx, s.quoteRecord(businessID, orderID, addressID, quote, "offered")); err != nil {
			return nil, err
		}
		return nil, &StaleQuoteError{Reason: "quote_expired", Fresh: fresh}
	}
	expiredOffer, err := s.repo.ExpiredOfferedQuote(ctx, businessID, quoteHash)
	if err != nil {
		return nil, err
	}
	if expiredOffer {
		return nil, &StaleQuoteError{Reason: "quote_expired", Fresh: fresh}
	}
	// A first payment may arrive before an offered row exists: accept it now.
	record, err := s.storeAcceptedQuote(ctx, businessID, orderID, addressID, quote)
	if err != nil {
		return nil, err
	}
	return record, nil
}

func (s *Service) storeAcceptedQuote(ctx context.Context, businessID, orderID uuid.UUID, addressID *uuid.UUID, quote Quote) (*QuoteRecord, error) {
	record := s.quoteRecord(businessID, orderID, addressID, quote, "accepted")
	if err := s.repo.CreateQuote(ctx, record); err != nil {
		return nil, err
	}
	if err := s.repo.SupersedeOrderQuotes(ctx, businessID, orderID, record.ID); err != nil {
		return nil, err
	}
	if err := s.repo.AttachQuoteToOrder(ctx, businessID, orderID, record.ID, "awaiting_payment"); err != nil {
		return nil, err
	}
	return record, nil
}

func (s *Service) quoteRecord(businessID, orderID uuid.UUID, addressID *uuid.UUID, quote Quote, status string) *QuoteRecord {
	breakdown, _ := json.Marshal(quote.Breakdown)
	applied, _ := json.Marshal(quote.Applied)
	zoneID := uuid.Nil
	if quote.Zone != nil {
		if parsed, err := uuid.Parse(quote.Zone.ID); err == nil {
			zoneID = parsed
		}
	}
	record := &QuoteRecord{
		BusinessID:       businessID,
		OrderID:          &orderID,
		AddressID:        addressID,
		Method:           quote.Method,
		FeeMinor:         quote.FeeMinor,
		Currency:         quote.Currency,
		DistanceKM:       quote.DistanceKM,
		Status:           status,
		Breakdown:        models.JSONB(breakdown),
		Applied:          models.JSONB(applied),
		InputsHash:       quote.InputsHash,
		ExpiresAt:        quote.ExpiresAt,
		Provider:         quote.Provider,
		ProviderQuoteRef: quote.ProviderQuoteRef,
	}
	if zoneID != uuid.Nil {
		record.ZoneID = &zoneID
	}
	return record
}

// SetOrderDeliveryState updates the delivery flow state on an order.
func (s *Service) SetOrderDeliveryState(ctx context.Context, businessID, orderID uuid.UUID, state string) error {
	return s.repo.SetOrderDeliveryState(ctx, businessID, orderID, state)
}
