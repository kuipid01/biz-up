// Package assistant implements the asynchronous AI responder for WhatsApp
// conversations whose status is "assistant". It subscribes to workflow outbox
// events, checks conversation ownership and idempotency, scans the merchant's
// active catalogue for relevant items, and sends grounded replies back through
// the conversation inbox and WhatsApp channel.
package assistant

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

type conversationLockContextKey struct{}

func WithConversationLockHeld(ctx context.Context) context.Context {
	return context.WithValue(ctx, conversationLockContextKey{}, true)
}

func ConversationLockHeld(ctx context.Context) bool {
	held, _ := ctx.Value(conversationLockContextKey{}).(bool)
	return held
}

// Store is the persistence and messaging boundary the AI assistant needs.
// Keeping it as a narrow interface lets the worker package remain independent
// of GORM and testable with an in-memory stub.
type Store interface {
	GetConversation(ctx context.Context, businessID, conversationID uuid.UUID) (*ConversationInfo, error)
	HasMessageByClientID(ctx context.Context, conversationID uuid.UUID, clientID string) (bool, error)
	ListRecentMessages(ctx context.Context, conversationID uuid.UUID, limit int) ([]ChatMessage, error)
	GetBusiness(ctx context.Context, businessID uuid.UUID) (*BusinessInfo, error)
	CountActiveProducts(ctx context.Context, businessID uuid.UUID) (int64, error)
	SearchActiveProducts(ctx context.Context, businessID uuid.UUID, terms []string, limit int) ([]StoreProduct, error)
	LoadOrderContext(ctx context.Context, businessID, conversationID uuid.UUID) (*OrderContext, error)
	ApplyCart(ctx context.Context, req CartUpdateRequest) (*OrderContext, error)
	NegotiatePrice(ctx context.Context, req NegotiateRequest) (*NegotiateResult, error)
	Checkout(ctx context.Context, req CheckoutRequest) (*CheckoutResult, error)
	ConfirmPaidOrder(ctx context.Context, businessID, orderID uuid.UUID) error
	SendAssistantReply(ctx context.Context, req ReplyRequest) (*ReplyResult, error)
	HandoverToHuman(ctx context.Context, req HandoverRequest) (*ReplyResult, error)
}

// UsageMeter records AI token consumption for billing. Optional so tests and
// environments without billing continue to run cleanly.
type UsageMeter interface {
	RecordAIUsage(ctx context.Context, businessID uuid.UUID, response ai.Response, occurredAt time.Time) error
}

// Config bounds queue capacity, worker concurrency, and AI context sizes.
type Config struct {
	QueueDepth              int
	Workers                 int
	EnqueueBudget           time.Duration
	RecentMessageLimit      int
	SmallCatalogueThreshold int64
	SearchResultLimit       int
	RequestTimeout          time.Duration
}

func (c Config) withDefaults() Config {
	if c.QueueDepth <= 0 {
		c.QueueDepth = 256
	}
	if c.Workers <= 0 {
		c.Workers = 4
	}
	if c.EnqueueBudget <= 0 {
		c.EnqueueBudget = 2 * time.Second
	}
	if c.RecentMessageLimit <= 0 {
		c.RecentMessageLimit = 20
	}
	if c.SmallCatalogueThreshold <= 0 {
		c.SmallCatalogueThreshold = 40
	}
	if c.SearchResultLimit <= 0 {
		c.SearchResultLimit = 15
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = 45 * time.Second
	}
	return c
}

// ConversationInfo describes the conversation state needed before generating
// an automated reply.
type ConversationInfo struct {
	ID                  uuid.UUID
	BusinessID          uuid.UUID
	Channel             string
	Status              string
	ChannelConnectionID *uuid.UUID
	CustomerName        string
	CustomerPhone       string
	LastMessageAt       time.Time
	// CustomerNameKnown is true only when the linked customer carries a real
	// person's name. WhatsApp customers start with their phone number as a
	// placeholder name; those must still be asked for their name before they
	// can check out. CustomerName is empty in that case, so the model never
	// greets a buyer by their phone number or by a placeholder.
	CustomerNameKnown bool
	// Summary is the compact rolling conversation summary (Layer 2). It must
	// never override structured business state from the database.
	Summary ConversationSummary
}

// ConversationSummary is the compact rolling summary of conversational context
// that is not already represented by structured business state.
type ConversationSummary struct {
	Preferences       []string `json:"preferences,omitempty"`
	OpenRequests      []string `json:"open_requests,omitempty"`
	Commitments       []string `json:"commitments,omitempty"`
	Complaints        []string `json:"complaints,omitempty"`
	ConversationNotes []string `json:"conversation_notes,omitempty"`
}

// ChatMessage is a single turn in the conversation history passed as context.
type ChatMessage struct {
	ID                uuid.UUID
	SenderRole        string
	Text              string
	MediaType         string
	ProviderMessageID string
	CreatedAt         time.Time
}

// BusinessInfo provides store identity and currency formatting to the model.
type BusinessInfo struct {
	ID             uuid.UUID
	Name           string
	Description    string
	BusinessType   string
	Country        string
	Currency       string
	PaymentMethods []PaymentMethod
}

type PaymentMethod struct {
	ID          string
	Name        string
	Description string
	Type        string
	Enabled     bool
}

// StoreProduct is an active product snapshot enriched with variants and URL.
type StoreProduct struct {
	ID          uuid.UUID
	Title       string
	Description string
	Category    string
	Attributes  map[string]any
	URL         string
	Variants    []StoreVariant
}

// StoreVariant represents one purchasable SKU/option combination on a product.
type StoreVariant struct {
	ID         uuid.UUID
	SKU        string
	PriceMinor int64
	Options    map[string]any
	Attributes map[string]any
}

// ─── Conversational cart and checkout ────────────────────────────────────────

// DraftItem is one line of the conversation's living cart. Prices are always
// copied from the database when the cart is written, never from the model.
type DraftItem struct {
	ProductID      uuid.UUID `json:"product_id"`
	VariantID      uuid.UUID `json:"variant_id"`
	SKU            string    `json:"sku"`
	Title          string    `json:"title"`
	VariantName    string    `json:"variant_name,omitempty"`
	Quantity       int       `json:"quantity"`
	UnitPriceMinor int64     `json:"unit_price_minor"`
	// NegotiatedUnitMinor is the validated concession price for this line. It
	// is never taken from the model: the pricing module writes it after checking
	// the offer against the store's policy bounds.
	NegotiatedUnitMinor int64      `json:"negotiated_unit_minor,omitempty"`
	OfferID             string     `json:"offer_id,omitempty"`
	OfferExpiresAt      *time.Time `json:"offer_expires_at,omitempty"`
}

// DraftOrder is the structured cart persisted on conversations.draft_order. All
// money fields are computed in Go from live variant prices.
type DraftOrder struct {
	Items                      []DraftItem      `json:"items"`
	Currency                   string           `json:"currency,omitempty"`
	FulfillmentMode            string           `json:"fulfillment_mode,omitempty"`
	ShippingFeeMinor           int64            `json:"shipping_fee_minor,omitempty"`
	DiscountMinor              int64            `json:"discount_minor,omitempty"`
	SubtotalMinor              int64            `json:"subtotal_minor,omitempty"`
	TotalMinor                 int64            `json:"total_minor,omitempty"`
	CheckoutMethod             string           `json:"checkout_method,omitempty"`
	PaymentLink                string           `json:"payment_link,omitempty"`
	OrderNumber                string           `json:"order_number,omitempty"`
	AwaitingReceipt            bool             `json:"awaiting_receipt,omitempty"`
	CODConfirmationPending     bool             `json:"cod_confirmation_pending,omitempty"`
	CODConfirmationFingerprint string           `json:"cod_confirmation_fingerprint,omitempty"`
	Delivery                   *DeliveryAddress `json:"delivery,omitempty"`
}

// DeliveryAddress is the delivery destination captured before payment. It is a
// snapshot: the customer_addresses row keeps the reusable copy.
type DeliveryAddress struct {
	AddressID  uuid.UUID `json:"address_id,omitempty"`
	Label      string    `json:"label,omitempty"`
	Recipient  string    `json:"recipient,omitempty"`
	Phone      string    `json:"phone,omitempty"`
	Line1      string    `json:"line1"`
	Line2      string    `json:"line2,omitempty"`
	City       string    `json:"city,omitempty"`
	State      string    `json:"state,omitempty"`
	Country    string    `json:"country,omitempty"`
	PostalCode string    `json:"postal_code,omitempty"`
	Latitude   float64   `json:"latitude,omitempty"`
	Longitude  float64   `json:"longitude,omitempty"`
	Confirmed  bool      `json:"confirmed,omitempty"`
}

// OneLine renders the address for chat messages.
func (a DeliveryAddress) OneLine() string {
	parts := make([]string, 0, 4)
	for _, value := range []string{a.Line1, a.Line2, a.City, a.State, a.Country} {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, ", ")
}

// DeliveryQuote is the shipping fee for one destination and cart subtotal.
type DeliveryQuote struct {
	Required bool   `json:"required"`
	FeeMinor int64  `json:"fee_minor"`
	ZoneName string `json:"zone_name,omitempty"`
	ZoneID   string `json:"zone_id,omitempty"`
}

type DeliveryZoneRef struct {
	ID   string
	Name string
}

// ShipmentContext describes a carrier booking linked to the order.
type ShipmentContext struct {
	Provider       string
	Courier        string
	TrackingNumber string
	TrackingURL    string
	Status         string
}

// DeliveryContext is the fulfilment state shown to the model every turn.
type DeliveryContext struct {
	Required   bool
	Address    *DeliveryAddress
	FeeMinor   int64
	ZoneName   string
	ZoneID     string
	CODZoneID  string
	State      string
	RiderName  string
	RiderPhone string
	ETAMinutes *int
	Shipment   *ShipmentContext
	// RiderAssigned is true once a rider holds the job. The name and phone
	// above stay empty until then, so the model never greets a rider who
	// does not exist yet.
	RiderAssigned bool
	// AssignedAt, AcceptedAt, PickedUpAt and DeliveredAt are the recorded
	// moments of each step, when the delivery has reached them.
	AssignedAt  *time.Time
	AcceptedAt  *time.Time
	PickedUpAt  *time.Time
	DeliveredAt *time.Time
	// PickupProofRecorded and DeliveryProofRecorded say whether the rider
	// sent the pickup and delivery photos. The photos themselves are never
	// put in the prompt; only the fact that they exist matters to the reply.
	PickupProofRecorded   bool
	PickupProofAt         *time.Time
	DeliveryProofRecorded bool
	DeliveryProofAt       *time.Time
	// RiderVehicleType and RiderVehiclePlate help the customer spot the
	// rider at the door.
	RiderVehicleType  string
	RiderVehiclePlate string
	// RiderLatitude and RiderLongitude are the rider's exact last reported
	// place. They are set only while the delivery is in progress (see
	// DeliveryLocationVisible); after delivery the context carries no
	// location at all.
	RiderLatitude          *float64
	RiderLongitude         *float64
	RiderLocationUpdatedAt *time.Time
}

// DeliveryLocationVisible reports whether the rider's exact location may be
// shared for a delivery in this state. True only while the parcel is moving:
// a rider is assigned, on the way to the store, or carrying the parcel. Once
// the delivery is delivered, failed, returned or cancelled, the exact place
// is hidden.
func DeliveryLocationVisible(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "assigned", "accepted", "arrived", "picked_up", "in_transit":
		return true
	}
	return false
}

// IsEmpty reports whether the customer has nothing in the cart yet.
func (d DraftOrder) IsEmpty() bool { return len(d.Items) == 0 }

// ItemCount is the total quantity across cart lines.
func (d DraftOrder) ItemCount() int {
	total := 0
	for _, item := range d.Items {
		total += item.Quantity
	}
	return total
}

// Recalculate recomputes subtotal, negotiated discount and total from item
// unit prices. The discount is derived from validated negotiated prices only,
// so no caller can widen it by editing a total.
func (d *DraftOrder) Recalculate(currency string) {
	var subtotal, discount int64
	for _, item := range d.Items {
		subtotal += int64(item.Quantity) * item.UnitPriceMinor
		if item.NegotiatedUnitMinor > 0 && item.NegotiatedUnitMinor < item.UnitPriceMinor {
			discount += int64(item.Quantity) * (item.UnitPriceMinor - item.NegotiatedUnitMinor)
		}
	}
	d.SubtotalMinor = subtotal
	d.DiscountMinor = discount
	total := subtotal - discount + d.ShippingFeeMinor
	if total < 0 {
		total = 0
	}
	d.TotalMinor = total
	if currency != "" {
		d.Currency = currency
	}
}

// BankDetails is the merchant's bank transfer destination.
type BankDetails struct {
	ID            string
	BankName      string
	BankCode      string
	AccountNumber string
	AccountName   string
	IsDefault     bool
}

// Complete reports whether the details are usable for payment instructions.
func (b BankDetails) Complete() bool {
	return b.BankName != "" && b.AccountNumber != "" && b.AccountName != ""
}

// CODPolicy contains the store's customer-facing cash-on-delivery conditions.
type CODPolicy struct {
	MaxAmountMinor       int64    `json:"max_amount_minor"`
	RequireDeposit       bool     `json:"require_deposit"`
	DepositPercent       int      `json:"deposit_percent"`
	AllowedZones         []string `json:"-"`
	AllowedZoneIDs       []string `json:"allowed_zone_ids"`
	RestrictRepeatCancel bool     `json:"restrict_repeat_cancel"`
}

type CODEligibility struct {
	Allowed bool
	Reason  string
}

// PaymentOptions is the business payment configuration the assistant may offer.
type PaymentOptions struct {
	BankTransfer bool
	Bank         BankDetails
	BankAccounts []BankDetails
	// Card is an automated hosted checkout. The server uses Paystack when the
	// store connected it and PayConnect otherwise.
	Card      bool
	COD       bool
	CODPolicy CODPolicy
}

// HasAny reports whether the store can accept payment through the assistant.
func (p PaymentOptions) HasAny() bool {
	return p.BankTransfer || p.Card || p.COD
}

// AvailableMethods returns the checkout methods in customer-facing order.
func (p PaymentOptions) AvailableMethods() []string {
	methods := make([]string, 0, 3)
	if p.BankTransfer {
		methods = append(methods, "bank_transfer")
	}
	if p.Card {
		methods = append(methods, "card")
	}
	if p.COD {
		methods = append(methods, "cod")
	}
	return methods
}

// Supports reports whether one normalized method can be used right now.
func (p PaymentOptions) Supports(method string) bool {
	switch method {
	case "bank_transfer":
		return p.BankTransfer
	case "card", "payconnect", "paystack":
		return p.Card
	case "cod":
		return p.COD
	}
	return false
}

// OrderSummary is the live state of the order linked to a conversation.
type OrderSummary struct {
	ID            uuid.UUID
	OrderNumber   string
	PaymentStatus string
	OrderStatus   string
	TotalMinor    int64
}

// PricingLine is the server-resolved concession room for one cart line. The
// floor is the lowest amount the store allows; the model may propose anything
// in [floor, reference] and the server still validates it.
type PricingLine struct {
	SKU                string `json:"sku"`
	ReferenceMinor     int64  `json:"reference_price_minor"`
	FloorMinor         int64  `json:"floor_minor"`
	MaxDiscountBPS     int    `json:"max_discount_bps"`
	NegotiationEnabled bool   `json:"negotiation_enabled"`
	RequiresReview     bool   `json:"requires_review,omitempty"`
}

// PricingContext is the negotiation state the assistant may talk about.
type PricingContext struct {
	Lines []PricingLine `json:"lines"`
}

// OrderContext is the authoritative cart, payment and fulfilment state shown to
// the model on every turn.
type OrderContext struct {
	Draft       DraftOrder
	Payment     PaymentOptions
	ActiveOrder *OrderSummary
	Delivery    DeliveryContext
	Pricing     PricingContext
	// OrderPageURL is the signed customer order-page link. It is written
	// into the tracking reply only when the customer asks about the order;
	// ordinary replies never carry it.
	OrderPageURL string
}

// CartItemInput is one requested cart line. The SKU must exist in the active
// catalogue; the server resolves the price and product identifiers.
type CartItemInput struct {
	SKU      string
	Quantity int
}

// CartUpdateRequest applies a structured cart edit. SetItems, when present, is
// the complete desired cart; RemoveSKUs filters lines by SKU; Clear empties it.
type CartUpdateRequest struct {
	BusinessID     uuid.UUID
	ConversationID uuid.UUID
	SetItems       *[]CartItemInput
	RemoveSKUs     []string
	Clear          bool
}

// CheckoutRequest asks the server to create or refresh the pending order and
// produce payment instructions for one method (empty means "ask the customer").
type CheckoutRequest struct {
	BusinessID       uuid.UUID
	ConversationID   uuid.UUID
	Method           string
	FulfillmentMode  string
	QuoteHash        string
	BankAccountID    string
	CustomerName     string
	CustomerPhone    string
	CustomerEmail    string
	ConfirmationText string
}

// NegotiateRequest asks the server to price one cart line at a suggested amount.
// The suggestion is untrusted: the pricing module clamps it to policy.
type NegotiateRequest struct {
	BusinessID     uuid.UUID
	ConversationID uuid.UUID
	SKU            string
	AmountMinor    *int64
}

// NegotiateResult carries the server-composed price message. Handover is set
// when policy forbids the server from making an offer at all.
type NegotiateResult struct {
	Context        *OrderContext
	Message        string
	Handover       bool
	HandoverReason string
}

// CheckoutResult carries the composed customer message. Handover is set when
// the store cannot safely complete checkout without a human.
type CheckoutResult struct {
	Context        *OrderContext
	Message        string
	Handover       bool
	HandoverReason string
}

// PaymentLinkRequest creates a hosted checkout link for one order.
type PaymentLinkRequest struct {
	AmountMinor   int64
	Currency      string
	Reference     string
	Description   string
	CustomerName  string
	CustomerPhone string
	// CustomerEmail is required by PayConnect for the payment receipt.
	CustomerEmail string
}

// ReplyRequest asks the Store to save an assistant message (and optional
// product cards) to the inbox, broadcast SSE updates, and send on WhatsApp.
type ReplyRequest struct {
	BusinessID     uuid.UUID
	ConversationID uuid.UUID
	ClientID       string
	Text           string
	ProductIDs     []uuid.UUID

	// TemplateName and TemplateParams name an approved Meta template. When
	// Meta blocks free-form text because the 24 hour window is closed, the
	// send path retries once with this template so the customer still gets
	// the message. Empty means no fallback: the old error behaviour stays.
	TemplateName   string
	TemplateParams []string
}

// HandoverRequest escalates a conversation from "assistant" to "needs_human"
// while optionally sending a closing handoff message to the customer.
type HandoverRequest struct {
	BusinessID     uuid.UUID
	ConversationID uuid.UUID
	ClientID       string
	Reason         string
	ReplyText      string
}

// ReplyResult summarizes the persisted and dispatched message identifiers.
type ReplyResult struct {
	MessageID         uuid.UUID
	ProviderMessageID string
	ProductCardsSent  int
}

// intentPlan is the structured output of Stage 1 (query planning / store scan).
type intentPlan struct {
	Intent      string   `json:"intent"`
	SearchTerms []string `json:"search_terms"`
	NeedsStore  bool     `json:"needs_store"`
}

// assistantDecision is the structured output of Stage 2 (grounded reply).
type assistantDecision struct {
	Action         string           `json:"action"`
	ReplyText      string           `json:"reply_text"`
	ProductIDs     []string         `json:"product_ids"`
	HandoverReason string           `json:"handover_reason"`
	CartEdit       *cartEdit        `json:"cart_edit,omitempty"`
	Checkout       *checkoutIntent  `json:"checkout,omitempty"`
	Negotiate      *negotiateIntent `json:"negotiate,omitempty"`
	// Catalog is the model's live look-up request. The server runs it against
	// the live shop and adds the results before the model writes a reply.
	Catalog *catalogQuery `json:"catalog,omitempty"`
	// CustomerName is the buyer's real name when the latest message gives one
	// (for example "my name is Tunde Bakare"). The server validates it and
	// saves it to the customer record once; an empty value asks for a name.
	CustomerName string `json:"customer_name,omitempty"`
}

// catalogQuery is one live product look-up. Queries are short search phrases;
// SKUs are exact variant codes. Both are optional, but at least one is needed.
type catalogQuery struct {
	Queries []string `json:"queries,omitempty"`
	SKUs    []string `json:"skus,omitempty"`
}

// empty reports whether the model asked for a look-up without any search text.
func (q *catalogQuery) empty() bool {
	if q == nil {
		return true
	}
	for _, query := range q.Queries {
		if strings.TrimSpace(query) != "" {
			return false
		}
	}
	for _, sku := range q.SKUs {
		if strings.TrimSpace(sku) != "" {
			return false
		}
	}
	return true
}

// terms flattens the request into the search terms the store query accepts.
func (q *catalogQuery) terms() []string {
	if q == nil {
		return nil
	}
	out := make([]string, 0, len(q.Queries)+len(q.SKUs))
	seen := make(map[string]bool, cap(out))
	for _, list := range [][]string{q.Queries, q.SKUs} {
		for _, item := range list {
			clean := strings.TrimSpace(item)
			if clean == "" {
				continue
			}
			key := strings.ToLower(clean)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, clean)
			if len(out) == 8 {
				return out
			}
		}
	}
	return out
}

// cartEdit is the model's requested change to the living cart.
type cartEdit struct {
	SetItems   *[]cartItemInput `json:"set_items,omitempty"`
	RemoveSKUs []string         `json:"remove_skus,omitempty"`
	Clear      bool             `json:"clear,omitempty"`
}

type cartItemInput struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

// checkoutIntent names the payment method the customer chose, if any.
type checkoutIntent struct {
	Method        string `json:"method,omitempty"`
	BankAccountID string `json:"bank_account_id,omitempty"`
}

// negotiateIntent names the cart line the customer wants a better price on and
// the model's proposed amount, in minor units.
type negotiateIntent struct {
	SKU         string `json:"sku"`
	AmountMinor *int64 `json:"amount_minor,omitempty"`
}
