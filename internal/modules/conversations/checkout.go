package conversations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/deliveries"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/orders"
	"github.com/kuipid01/bizup/internal/platform/validator"
)

// OrderGateway is the subset of orders.Service used for conversational
// checkout. It is an interface so the cart logic stays testable and the
// conversations module never reaches into the orders repository.
type OrderGateway interface {
	CreateOrder(ctx context.Context, businessID uuid.UUID, dto orders.CreateOrderDTO) (*orders.Order, error)
	GetOrder(ctx context.Context, businessID, orderID uuid.UUID) (*orders.Order, error)
	UpdatePendingOrderItems(ctx context.Context, businessID, orderID uuid.UUID, items []orders.CreateOrderItemDTO, discount, deliveryFee, tax int64, paymentMethod string) (*orders.Order, error)
	SetDeliveryState(ctx context.Context, businessID, orderID uuid.UUID, state string) error
	SyncDeliveryFee(ctx context.Context, businessID, orderID uuid.UUID, fee int64) (*orders.Order, error)
}

// AssistantPaymentGateway is implemented by automations.Service. It exposes the
// store's enabled payment methods (from payment_settings) and hosted card
// checkout links without leaking payment credentials to the AI package.
type AssistantPaymentGateway interface {
	GetPaymentOptions(ctx context.Context, businessID uuid.UUID) (*assistant.PaymentOptions, error)
	CreateStorePaymentLink(ctx context.Context, businessID uuid.UUID, req assistant.PaymentLinkRequest) (string, error)
	ValidateCOD(ctx context.Context, businessID, customerID uuid.UUID, totalMinor int64, zoneID string) (*assistant.CODEligibility, error)
}

type deliveryZoneResolver interface {
	ResolveDeliveryZone(ctx context.Context, businessID uuid.UUID, country, state string) (*assistant.DeliveryZoneRef, error)
}

// DeliveryGateway is the subset of deliveries.Service needed to read a linked
// delivery and to create one once an order is paid.
type DeliveryGateway interface {
	OrderDelivery(ctx context.Context, businessID, orderID uuid.UUID) (*deliveries.Delivery, error)
	Create(ctx context.Context, businessID uuid.UUID, actor *uuid.UUID, in deliveries.CreateDeliveryInput) (*deliveries.Delivery, error)
}

// ShipmentSummary is the carrier booking shown in delivery context.
type ShipmentSummary struct {
	Provider       string
	Courier        string
	TrackingNumber string
	TrackingURL    string
	Status         string
}

// assistantDeliveryRepo is the read path for shipments linked to an order.
type assistantDeliveryRepo interface {
	ShipmentForOrder(ctx context.Context, businessID, orderID uuid.UUID) (*ShipmentSummary, error)
}

// assistantCheckoutRepo is the slice of the conversation repository the cart
// needs. It is satisfied by *Repository.
type assistantCheckoutRepo interface {
	FindActiveVariantsBySKUs(ctx context.Context, businessID uuid.UUID, skus []string) ([]ActiveVariantRow, error)
	SaveDraftOrder(ctx context.Context, businessID, conversationID uuid.UUID, draftOrder models.JSONB, activeOrderID *uuid.UUID) error
}

const (
	checkoutMethodBankTransfer = "bank_transfer"
	checkoutMethodCard         = "card"
	checkoutMethodCOD          = "cod"
)

func (s *Service) checkoutRepository() (assistantCheckoutRepo, bool) {
	repo, ok := s.repo.(assistantCheckoutRepo)
	return repo, ok
}

func decodeDraftOrder(raw models.JSONB) assistant.DraftOrder {
	var draft assistant.DraftOrder
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &draft)
	}
	return draft
}

func encodeDraftOrder(draft assistant.DraftOrder) models.JSONB {
	raw, err := json.Marshal(draft)
	if err != nil {
		return models.JSONB(`{}`)
	}
	return models.JSONB(raw)
}

// loadOrderContext returns the living cart, enabled payment methods and linked
// order for a conversation.
func (s *Service) loadOrderContext(ctx context.Context, businessID, conversationID uuid.UUID) (*assistant.OrderContext, error) {
	conv, err := s.repo.GetConversationByID(ctx, businessID, conversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, fmt.Errorf("conversation not found")
	}
	draft := decodeDraftOrder(conv.DraftOrder)
	if draft.Currency == "" {
		draft.Currency = s.businessCurrency(ctx, businessID)
	}
	return s.buildOrderContext(ctx, conv, draft), nil
}

func (s *Service) buildOrderContext(ctx context.Context, conv *Conversation, draft assistant.DraftOrder) *assistant.OrderContext {
	out := &assistant.OrderContext{
		Draft:    draft,
		Payment:  s.paymentOptions(ctx, conv.BusinessID),
		Delivery: assistant.DeliveryContext{},
	}
	if conv.ActiveOrderID != nil && s.orderGateway != nil {
		if order, err := s.orderGateway.GetOrder(ctx, conv.BusinessID, *conv.ActiveOrderID); err == nil && order != nil {
			out.ActiveOrder = orderSummary(order)
			out.OrderPageURL = s.orderPageURL(conv.BusinessID, order.ID)
		}
	}
	out.Delivery = s.deliveryContext(ctx, conv, draft)
	out.Pricing = s.pricingContext(ctx, conv, draft)
	return out
}

// deliveryContext derives the fulfilment state the assistant is allowed to talk
// about. It reads the cart, the linked delivery and any carrier shipment.
func (s *Service) deliveryContext(ctx context.Context, conv *Conversation, draft assistant.DraftOrder) assistant.DeliveryContext {
	quote := s.deliveryQuote(ctx, conv.BusinessID, draft)
	out := assistant.DeliveryContext{
		Required:  quote.Required,
		FeeMinor:  draft.ShippingFeeMinor,
		ZoneName:  quote.ZoneName,
		ZoneID:    quote.ZoneID,
		CODZoneID: s.deliveryCODZoneID(ctx, conv.BusinessID, draft),
	}
	if draft.FulfillmentMode == "pickup" {
		out.Required = false
		out.FeeMinor = 0
	} else if out.FeeMinor == 0 {
		out.FeeMinor = quote.FeeMinor
	}
	if draft.Delivery != nil {
		out.Address = draft.Delivery
	}

	if conv.ActiveOrderID != nil && s.deliveryGateway != nil {
		if delivery, err := s.deliveryGateway.OrderDelivery(ctx, conv.BusinessID, *conv.ActiveOrderID); err == nil && delivery != nil {
			out.State = delivery.Status
			out.RiderName = delivery.RiderName
			out.RiderPhone = delivery.RiderPhone
			out.RiderAssigned = delivery.RiderID != nil || delivery.RiderName != ""
			out.AssignedAt = delivery.AssignedAt
			out.AcceptedAt = delivery.AcceptedAt
			out.PickedUpAt = delivery.PickedUpAt
			out.DeliveredAt = delivery.DeliveredAt
			out.PickupProofRecorded = strings.TrimSpace(delivery.PickupProofURL) != ""
			out.PickupProofAt = delivery.PickupProofAt
			out.DeliveryProofRecorded = strings.TrimSpace(delivery.DeliveryProofURL) != ""
			out.DeliveryProofAt = delivery.DeliveryProofAt
			out.RiderVehicleType = delivery.RiderVehicleType
			out.RiderVehiclePlate = delivery.RiderVehiclePlate
			out.ETAMinutes = delivery.ETAMinutes
			// Privacy rule: the rider's exact place enters the model context
			// only while the parcel is travelling. After delivery (or failed,
			// returned, cancelled) the coordinates are never copied here, so
			// the model cannot repeat them even when asked.
			if assistant.DeliveryLocationVisible(delivery.Status) && delivery.CurrentLatitude != nil && delivery.CurrentLongitude != nil {
				out.RiderLatitude = delivery.CurrentLatitude
				out.RiderLongitude = delivery.CurrentLongitude
				out.RiderLocationUpdatedAt = delivery.LocationUpdatedAt
			}
			if out.Address == nil && strings.TrimSpace(delivery.AddressLine1) != "" {
				out.Address = &assistant.DeliveryAddress{
					Recipient: delivery.Recipient, Phone: delivery.Phone,
					Line1: delivery.AddressLine1, Line2: delivery.AddressLine2,
					City: delivery.City, State: delivery.State, Country: delivery.Country,
					PostalCode: delivery.PostalCode, Confirmed: true,
				}
			}
		}
	}

	if quote.Required && out.State == "" {
		switch {
		case out.Address == nil:
			out.State = "awaiting_address"
		case !out.Address.Confirmed:
			out.State = "address_confirmation_pending"
		default:
			out.State = "address_confirmed"
		}
	}

	if conv.ActiveOrderID != nil {
		if repo, ok := s.repo.(assistantDeliveryRepo); ok {
			if shipment, err := repo.ShipmentForOrder(ctx, conv.BusinessID, *conv.ActiveOrderID); err == nil && shipment != nil {
				out.Shipment = &assistant.ShipmentContext{
					Provider: shipment.Provider, Courier: shipment.Courier,
					TrackingNumber: shipment.TrackingNumber, TrackingURL: shipment.TrackingURL,
					Status: shipment.Status,
				}
			}
		}
	}
	return out
}

func (s *Service) deliveryQuote(ctx context.Context, businessID uuid.UUID, draft assistant.DraftOrder) assistant.DeliveryQuote {
	if draft.FulfillmentMode == "pickup" {
		return assistant.DeliveryQuote{}
	}
	if s.deliveryHubQuote == nil {
		return assistant.DeliveryQuote{Required: true}
	}
	options, err := s.deliveryHubQuote.Options(ctx, businessID)
	if err != nil {
		slog.Default().Warn("could not load Delivery Hub options for checkout",
			"business_id", businessID.String(), "error", err)
		return assistant.DeliveryQuote{Required: true}
	}
	if options == nil || !options.DeliveryAllowed {
		return assistant.DeliveryQuote{}
	}

	result := assistant.DeliveryQuote{Required: true}
	if draft.Delivery == nil || !validCoordinates(draft.Delivery.Latitude, draft.Delivery.Longitude) {
		return result
	}
	quote, err := s.deliveryHubQuote.CheckoutQuote(ctx, businessID,
		deliveryhub.Point{Lat: draft.Delivery.Latitude, Lng: draft.Delivery.Longitude},
		draft.SubtotalMinor-draft.DiscountMinor)
	if err != nil {
		slog.Default().Warn("could not quote delivery through Delivery Hub",
			"business_id", businessID.String(), "error", err)
		return result
	}
	if quote == nil || !quote.OK {
		return result
	}
	result.FeeMinor = quote.FeeMinor
	if quote.Zone != nil {
		result.ZoneName = quote.Zone.Name
		result.ZoneID = quote.Zone.ID
	}
	return result
}

func (s *Service) deliveryCODZoneID(ctx context.Context, businessID uuid.UUID, draft assistant.DraftOrder) string {
	if draft.Delivery == nil || s.paymentGateway == nil {
		return ""
	}
	resolver, ok := s.paymentGateway.(deliveryZoneResolver)
	if !ok {
		return ""
	}
	zone, err := resolver.ResolveDeliveryZone(ctx, businessID, draft.Delivery.Country, draft.Delivery.State)
	if err != nil {
		slog.Default().Warn("could not resolve cash-on-delivery region",
			"business_id", businessID.String(), "error", err)
		return ""
	}
	if zone == nil {
		return ""
	}
	return zone.ID
}

// assistantCheckoutLink issues a 24h secure link that opens the Mapbox address
// page for this conversation. It is created without a user because the
// assistant sends it, not a merchant.
func (s *Service) assistantCheckoutLink(ctx context.Context, conv *Conversation) (string, error) {
	if strings.TrimSpace(s.publicWebURL) == "" {
		return "", fmt.Errorf("public web URL is not configured")
	}
	token, err := randomToken(32)
	if err != nil {
		return "", err
	}
	grant := &ConversationAccessGrant{
		BusinessID:     conv.BusinessID,
		ConversationID: conv.ID,
		TokenHash:      hashToken(token),
		ExpiresAt:      s.now().UTC().Add(24 * time.Hour),
		AllowReplies:   true,
		AllowUploads:   true,
	}
	if err := s.repo.CreateAccessGrant(ctx, grant); err != nil {
		return "", err
	}
	return s.chatURL(token) + "?intent=delivery", nil
}

// savedDeliveryAddresses returns the customer's reusable addresses, default
// first. The assistant may only offer these; it never invents one.
func (s *Service) savedDeliveryAddresses(ctx context.Context, conv *Conversation) []assistant.DeliveryAddress {
	if s.customerAddresses == nil || conv.CustomerID == nil {
		return nil
	}
	rows, err := s.customerAddresses.ListAddresses(ctx, conv.BusinessID, *conv.CustomerID)
	if err != nil {
		return nil
	}
	out := make([]assistant.DeliveryAddress, 0, len(rows))
	for _, row := range rows {
		out = append(out, assistant.DeliveryAddress{
			AddressID: row.ID, Label: row.Label, Recipient: row.Recipient,
			Phone: trimmedStringPtr(row.Phone),
			Line1: row.AddressLine1, Line2: trimmedStringPtr(row.AddressLine2),
			City: row.City, State: row.State, Country: row.Country,
			PostalCode: trimmedStringPtr(row.PostalCode),
			Latitude:   coordinateValue(row.Latitude),
			Longitude:  coordinateValue(row.Longitude),
			Confirmed:  true,
		})
	}
	return out
}

func (s *Service) defaultSavedAddress(ctx context.Context, conv *Conversation) *assistant.DeliveryAddress {
	if s.customerAddresses == nil || conv.CustomerID == nil {
		return nil
	}
	rows, err := s.customerAddresses.ListAddresses(ctx, conv.BusinessID, *conv.CustomerID)
	if err != nil || len(rows) == 0 {
		return nil
	}
	chosen := rows[0]
	for _, row := range rows {
		if row.IsDefault {
			chosen = row
			break
		}
	}
	return &assistant.DeliveryAddress{
		AddressID: chosen.ID, Label: chosen.Label, Recipient: chosen.Recipient,
		Phone: trimmedStringPtr(chosen.Phone),
		Line1: chosen.AddressLine1, Line2: trimmedStringPtr(chosen.AddressLine2),
		City: chosen.City, State: chosen.State, Country: chosen.Country,
		PostalCode: trimmedStringPtr(chosen.PostalCode),
		Latitude:   coordinateValue(chosen.Latitude),
		Longitude:  coordinateValue(chosen.Longitude),
		Confirmed:  true,
	}
}

func coordinateValue(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func trimmedStringPtr(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func (s *Service) paymentOptions(ctx context.Context, businessID uuid.UUID) assistant.PaymentOptions {
	if s.paymentGateway == nil {
		return assistant.PaymentOptions{}
	}
	options, err := s.paymentGateway.GetPaymentOptions(ctx, businessID)
	if err != nil || options == nil {
		slog.Default().Warn("could not load payment methods for the AI assistant",
			"business_id", businessID.String(),
			"error", err,
		)
		return assistant.PaymentOptions{}
	}
	return *options
}

func (s *Service) businessCurrency(ctx context.Context, businessID uuid.UUID) string {
	business, err := s.repo.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(business.Currency))
}

// paymentReceiptEmail picks the address the card provider sends the receipt to. The
// customer's own email wins; the store owner's account email is the fallback so
// a WhatsApp customer without an email can still pay.
func (s *Service) paymentReceiptEmail(ctx context.Context, conv *Conversation) string {
	if conv.Customer != nil && conv.Customer.Email != nil {
		if email := strings.TrimSpace(*conv.Customer.Email); email != "" {
			return email
		}
	}
	ownerRepo, ok := s.repo.(interface {
		BusinessOwnerEmail(context.Context, uuid.UUID) (string, error)
	})
	if !ok {
		return ""
	}
	email, err := ownerRepo.BusinessOwnerEmail(ctx, conv.BusinessID)
	if err != nil {
		return ""
	}
	return email
}

// applyCart applies a structured cart edit. Every SKU is resolved against the
// active catalogue and every price is taken from the database, never from the
// model. A changed cart invalidates the previous link and receipt expectation;
// the linked pending order is repriced the next time checkout runs.
func (s *Service) applyCart(ctx context.Context, req assistant.CartUpdateRequest) (*assistant.OrderContext, error) {
	conv, err := s.repo.GetConversationByID(ctx, req.BusinessID, req.ConversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, fmt.Errorf("conversation not found")
	}
	repo, ok := s.checkoutRepository()
	if !ok {
		return nil, fmt.Errorf("conversation repository does not support draft orders")
	}

	draft := decodeDraftOrder(conv.DraftOrder)
	if req.Clear {
		draft.Items = nil
	}
	if req.SetItems != nil {
		items, err := s.resolveCartItems(ctx, req.BusinessID, *req.SetItems)
		if err != nil {
			return nil, err
		}
		// A still-valid negotiated price survives an "add two more" edit; an
		// expired one does not, and the total falls back to the list price.
		draft.Items = carryNegotiation(draft.Items, items, s.now().UTC())
	}
	if len(req.RemoveSKUs) > 0 {
		removed := make(map[string]bool, len(req.RemoveSKUs))
		for _, sku := range req.RemoveSKUs {
			removed[strings.ToLower(strings.TrimSpace(sku))] = true
		}
		kept := make([]assistant.DraftItem, 0, len(draft.Items))
		for _, item := range draft.Items {
			if removed[strings.ToLower(strings.TrimSpace(item.SKU))] {
				continue
			}
			kept = append(kept, item)
		}
		draft.Items = kept
	}

	currency := s.businessCurrency(ctx, req.BusinessID)
	if currency == "" {
		currency = draft.Currency
	}
	draft.Recalculate(currency)
	draft.CheckoutMethod = ""
	draft.PaymentLink = ""
	draft.AwaitingReceipt = false
	draft.CODConfirmationPending = false
	draft.CODConfirmationFingerprint = ""

	if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
		return nil, err
	}
	return s.buildOrderContext(ctx, conv, draft), nil
}

func (s *Service) resolveCartItems(ctx context.Context, businessID uuid.UUID, inputs []assistant.CartItemInput) ([]assistant.DraftItem, error) {
	order := make([]string, 0, len(inputs))
	quantities := make(map[string]int, len(inputs))
	for _, input := range inputs {
		sku := strings.ToLower(strings.TrimSpace(input.SKU))
		if sku == "" || input.Quantity <= 0 {
			continue
		}
		if _, seen := quantities[sku]; !seen {
			order = append(order, sku)
		}
		quantities[sku] += input.Quantity
		if quantities[sku] > 99 {
			quantities[sku] = 99
		}
	}
	if len(order) == 0 {
		return nil, nil
	}

	repo, ok := s.checkoutRepository()
	if !ok {
		return nil, fmt.Errorf("conversation repository does not support draft orders")
	}
	rows, err := repo.FindActiveVariantsBySKUs(ctx, businessID, order)
	if err != nil {
		return nil, err
	}
	bySKU := make(map[string]ActiveVariantRow, len(rows))
	for _, row := range rows {
		bySKU[strings.ToLower(row.SKU)] = row
	}

	missing := make([]string, 0)
	items := make([]assistant.DraftItem, 0, len(order))
	for _, sku := range order {
		row, found := bySKU[sku]
		if !found {
			missing = append(missing, sku)
			continue
		}
		items = append(items, assistant.DraftItem{
			ProductID:      row.ProductID,
			VariantID:      row.VariantID,
			SKU:            row.SKU,
			Title:          row.ProductTitle,
			VariantName:    variantNameFromOptions(row.Options),
			Quantity:       quantities[sku],
			UnitPriceMinor: row.NormalPriceMinor,
		})
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("items are no longer available: %s", strings.Join(missing, ", "))
	}
	return items, nil
}

// ensureCustomerName enforces "only customers with names can make purchases".
// When the conversation's customer already has a real name it reports
// blocked=false. When the request itself carries a new real name (from the
// AI, or already typed as the delivery recipient on the web page) it saves
// that name once and reports blocked=false. Otherwise it returns a friendly
// result asking for the name once, with blocked=true, and no order, address
// link or payment instruction is produced.
func (s *Service) ensureCustomerName(ctx context.Context, conv *Conversation, req assistant.CheckoutRequest) (*assistant.CheckoutResult, bool, error) {
	if conv == nil {
		return nil, false, nil
	}
	phone := ""
	if conv.Customer != nil {
		phone = conv.Customer.CustomerPhoneString()
	}
	if phone == "" {
		phone = strings.TrimSpace(req.CustomerPhone)
	}

	if realCustomerNameKnown(conv, phone) {
		return nil, false, nil
	}

	// A name carried by this request counts: the AI passes the name the
	// customer just gave, and the web checkout passes the recipient typed on
	// the address form. Save it once, then continue checkout.
	candidate := strings.TrimSpace(req.CustomerName)
	if !customers.IsPlaceholderName(candidate, phone) && conv.CustomerID != nil && s.customerFinder != nil {
		if err := s.customerFinder.SetCustomerName(ctx, conv.BusinessID, *conv.CustomerID, candidate); err == nil {
			if conv.Customer != nil {
				first, last := customers.SplitName(candidate)
				conv.Customer.FirstName = first
				conv.Customer.LastName = last
			}
			return nil, false, nil
		}
		// Saving failed (for example the finder is not configured in a test):
		// fall through and ask, rather than checking out a nameless customer.
	}

	return &assistant.CheckoutResult{
		Message: "Before I place your order, may I have your name? I need it once so I can set up your order and delivery.",
	}, true, nil
}

// ensureCustomerEmail enforces "card checkout needs a payer email". When the
// customer already has an email it reports blocked=false. When the request
// carries a new valid email it saves it once and reports blocked=false.
// Otherwise it asks for the email once, with blocked=true, and no order or
// payment link is produced. COD and bank transfer never call this gate.
func (s *Service) ensureCustomerEmail(ctx context.Context, conv *Conversation, req assistant.CheckoutRequest) (*assistant.CheckoutResult, bool, error) {
	if conv == nil {
		return nil, false, nil
	}
	// An existing email is never overwritten silently.
	if conv.Customer != nil && conv.Customer.Email != nil && strings.TrimSpace(*conv.Customer.Email) != "" {
		return nil, false, nil
	}

	candidate := strings.TrimSpace(req.CustomerEmail)
	if candidate != "" {
		normalized, err := validator.NormalizeEmail(candidate)
		if err != nil {
			return &assistant.CheckoutResult{
				Message: "That doesn't look like a valid email address. Please provide a valid email so I can send your secure payment link.",
			}, true, nil
		}
		if conv.CustomerID != nil && s.customerFinder != nil {
			if err := s.customerFinder.SetCustomerEmail(ctx, conv.BusinessID, *conv.CustomerID, normalized); err == nil {
				if conv.Customer != nil {
					value := normalized
					conv.Customer.Email = &value
				}
				return nil, false, nil
			}
			// Saving failed (for example the finder is not configured in a test):
			// fall through and ask, rather than checking out without an email.
		}
	}

	return &assistant.CheckoutResult{
		Message: "I need an email address to send your secure payment link. Please provide your email address.",
	}, true, nil
}

// realCustomerNameKnown reports whether the conversation's customer carries a
// real person's name. The phone-as-name placeholder and the WhatsApp test
// placeholder ("WhatsApp Lead") are not real names.
func realCustomerNameKnown(conv *Conversation, phone string) bool {
	if conv == nil || conv.Customer == nil {
		return false
	}
	name := conv.Customer.DisplayName()
	if name == "" || strings.EqualFold(name, "WhatsApp Lead") {
		return false
	}
	if !conv.Customer.HasRealName() {
		return false
	}
	return !customers.IsPlaceholderName(name, phone)
}

// checkout creates or refreshes the pending order for the current cart and
// returns the payment instructions for one enabled method.
func (s *Service) checkout(ctx context.Context, req assistant.CheckoutRequest) (*assistant.CheckoutResult, error) {
	conv, err := s.repo.GetConversationByID(ctx, req.BusinessID, req.ConversationID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, fmt.Errorf("conversation not found")
	}
	repo, ok := s.checkoutRepository()
	if !ok {
		return nil, fmt.Errorf("conversation repository does not support draft orders")
	}

	// Only customers with a real name can buy. A WhatsApp customer starts with
	// their phone number as a placeholder name; ask once, save the name they
	// give, and only then continue. The gate runs before any address link or
	// order is produced, so nothing is created for a nameless customer.
	if result, blocked, err := s.ensureCustomerName(ctx, conv, req); err != nil {
		return nil, err
	} else if blocked {
		return result, nil
	}

	draft := decodeDraftOrder(conv.DraftOrder)
	if currency := s.businessCurrency(ctx, req.BusinessID); currency != "" {
		draft.Currency = currency
	}
	options := s.paymentOptions(ctx, req.BusinessID)
	current := s.buildOrderContext(ctx, conv, draft)
	var deliveryOptions *deliveryhub.CheckoutOptions
	if s.deliveryHubQuote != nil {
		var err error
		deliveryOptions, err = s.deliveryHubQuote.Options(ctx, req.BusinessID)
		if err != nil {
			return nil, fmt.Errorf("load Delivery Hub checkout options: %w", err)
		}
	}
	fulfillmentMode := strings.ToLower(strings.TrimSpace(req.FulfillmentMode))
	if fulfillmentMode == "" {
		fulfillmentMode = strings.ToLower(strings.TrimSpace(draft.FulfillmentMode))
	}
	if fulfillmentMode == "" {
		fulfillmentMode = "delivery"
		if deliveryOptions != nil && !deliveryOptions.DeliveryAllowed && deliveryOptions.PickupAllowed {
			fulfillmentMode = "pickup"
		}
	}
	if fulfillmentMode != "delivery" && fulfillmentMode != "pickup" {
		return nil, fmt.Errorf("unsupported fulfillment mode %q", fulfillmentMode)
	}
	if deliveryOptions == nil {
		return &assistant.CheckoutResult{
			Context: current,
			Message: "Delivery checkout is unavailable until this store finishes setting up Delivery Hub.",
		}, nil
	}
	if fulfillmentMode == "delivery" && !deliveryOptions.DeliveryAllowed {
		return &assistant.CheckoutResult{Context: current, Message: "This store is not accepting delivery orders right now."}, nil
	}
	if fulfillmentMode == "pickup" && !deliveryOptions.PickupAllowed {
		return &assistant.CheckoutResult{Context: current, Message: "Pickup is not available for this store."}, nil
	}
	draft.FulfillmentMode = fulfillmentMode
	if fulfillmentMode == "pickup" {
		draft.ShippingFeeMinor = 0
	}

	// A negotiated price is held for a short window. Once it lapses the order
	// must be priced at the list price again, and the customer has to confirm
	// the new total before any payment instructions are produced.
	draft.Recalculate(draft.Currency)
	// Never charge the same cart twice. A paid order whose lines match the
	// current cart is the post-payment address fallback, so the address is all
	// we still need. A paid order with different lines means the customer has
	// started a new order, so the conversation is detached from the old one
	// and a fresh payable order is created below.
	if conv.ActiveOrderID != nil && s.orderGateway != nil {
		if existing, err := s.orderGateway.GetOrder(ctx, req.BusinessID, *conv.ActiveOrderID); err == nil && existing != nil &&
			existing.PaymentStatus == orders.PaymentStatusPaid {
			if paidOrderMatchesDraft(existing, draft) {
				return &assistant.CheckoutResult{
					Context: current,
					Message: fmt.Sprintf("Order %s is already paid, so there is nothing to charge again. Tell me if you would like to order something new.", existing.OrderNumber),
				}, nil
			}
			conv.ActiveOrderID = nil
			current.ActiveOrder = nil
		}
	}

	// A negotiated price is held for a short window. Once it lapses the order
	// must be priced at the list price again, and the customer has to confirm
	// the new total before any payment instructions are produced.
	draft.Recalculate(draft.Currency)
	if expired := expireNegotiatedOffers(&draft, s.now().UTC()); len(expired) > 0 {
		draft.Recalculate(draft.Currency)
		if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
			return nil, err
		}
		return &assistant.CheckoutResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: fmt.Sprintf("The negotiated price on %s has expired, so the total is now %s. Reply YES to continue at this price.",
				strings.Join(expired, ", "), assistant.FormatMoney(draft.TotalMinor, draft.Currency)),
		}, nil
	}

	if draft.IsEmpty() {
		return &assistant.CheckoutResult{
			Context: current,
			Message: "Your cart is empty right now. Tell me what you'd like to add and I'll set it up.",
		}, nil
	}
	if !options.HasAny() {
		return &assistant.CheckoutResult{
			Context:        current,
			Message:        "I can't take payment in this chat right now. Let me connect you with the store owner so they can complete your order.",
			Handover:       true,
			HandoverReason: "No payment method is configured for this store.",
		}, nil
	}

	// Delivery is priced only by Delivery Hub and requires the customer's pin.
	if fulfillmentMode == "delivery" {
		quote := s.deliveryQuote(ctx, req.BusinessID, draft)
		if draft.Delivery == nil {
			link, linkErr := s.assistantCheckoutLink(ctx, conv)
			if linkErr != nil {
				return nil, linkErr
			}

			if saved := s.defaultSavedAddress(ctx, conv); saved != nil {
				saved.Confirmed = false
				draft.Delivery = saved
				if !validCoordinates(saved.Latitude, saved.Longitude) {
					draft.ShippingFeeMinor = 0
					draft.Recalculate(draft.Currency)
					if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
						return nil, err
					}
					return &assistant.CheckoutResult{
						Context: s.buildOrderContext(ctx, conv, draft),
						Message: fmt.Sprintf("I found your saved address, but need its exact map pin to calculate delivery. Add the pin here: %s", link),
					}, nil
				}
				quote = s.deliveryQuote(ctx, req.BusinessID, draft)
				draft.ShippingFeeMinor = quote.FeeMinor
				draft.Recalculate(draft.Currency)
				if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
					return nil, err
				}
				return &assistant.CheckoutResult{
					Context: s.buildOrderContext(ctx, conv, draft),
					Message: fmt.Sprintf("I have your delivery address as %s. Is that correct?\n\nReply YES and I'll set up payment, or choose a different address here: %s",
						saved.OneLine(), link),
				}, nil
			}

			return &assistant.CheckoutResult{
				Context: current,
				Message: "Before I can take payment I need your delivery address. Pick your exact spot on the map here: " + link,
			}, nil
		}

		if !validCoordinates(draft.Delivery.Latitude, draft.Delivery.Longitude) {
			link, linkErr := s.assistantCheckoutLink(ctx, conv)
			if linkErr != nil {
				return nil, linkErr
			}
			draft.ShippingFeeMinor = 0
			draft.Recalculate(draft.Currency)
			return &assistant.CheckoutResult{
				Context: s.buildOrderContext(ctx, conv, draft),
				Message: "I need the exact delivery location on the map before I can calculate the delivery fee. Add the pin here: " + link,
			}, nil
		}
		if !draft.Delivery.Confirmed {
			draft.Delivery.Confirmed = true
		}
		live := s.checkoutQuote(ctx, req.BusinessID, draft)
		if live == nil || !live.OK {
			message := "Delivery is not available for this location right now. Choose another address or pick up instead."
			if live != nil && strings.TrimSpace(live.Message) != "" {
				message = live.Message
			}
			return &assistant.CheckoutResult{Context: current, Message: message}, nil
		}
		draft.ShippingFeeMinor = live.FeeMinor
		draft.Recalculate(draft.Currency)
	}

	method := assistant.NormalizeCheckoutMethod(req.Method)
	if method == "" {
		available := options.AvailableMethods()
		if len(available) > 1 {
			// Keep the address and its fee on the draft even while the customer
			// is still choosing a payment method.
			if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
				return nil, err
			}
			return &assistant.CheckoutResult{
				Context: s.buildOrderContext(ctx, conv, draft),
				Message: assistant.CheckoutChoiceText(draft, options),
			}, nil
		}
		method = available[0]
	}
	if !options.Supports(method) {
		return &assistant.CheckoutResult{
			Context: current,
			Message: "That payment method isn't available right now.\n\n" + assistant.CheckoutChoiceText(draft, options),
		}, nil
	}
	if method == checkoutMethodCOD && draft.CODConfirmationPending &&
		assistant.IsExplicitCODDecline(req.ConfirmationText) {
		draft.CODConfirmationPending = false
		draft.CODConfirmationFingerprint = ""
		if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
			return nil, err
		}
		return &assistant.CheckoutResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: "No problem. I have not placed a cash-on-delivery order. Let me know if you would like to use another payment method.",
		}, nil
	}
	bank := options.Bank
	if method == checkoutMethodBankTransfer {
		selected := strings.TrimSpace(req.BankAccountID)
		if selected != "" {
			found := false
			for _, account := range options.BankAccounts {
				if account.ID == selected {
					bank = account
					found = true
					break
				}
			}
			if !found {
				return &assistant.CheckoutResult{
					Context: current,
					Message: "That bank account is not available. Please choose one from the store's available transfer accounts.",
				}, nil
			}
		}
	}
	if method == checkoutMethodCOD {
		customerID := uuid.Nil
		if conv.CustomerID != nil {
			customerID = *conv.CustomerID
		}
		deliveryContext := s.deliveryContext(ctx, conv, draft)
		eligibility, err := s.paymentGateway.ValidateCOD(ctx, req.BusinessID, customerID, draft.TotalMinor, deliveryContext.CODZoneID)
		if err != nil {
			return nil, fmt.Errorf("validate cash-on-delivery eligibility: %w", err)
		}
		if eligibility == nil || !eligibility.Allowed {
			reason := "Cash on delivery is not available for this order."
			if eligibility != nil && strings.TrimSpace(eligibility.Reason) != "" {
				reason = eligibility.Reason
			}
			result := &assistant.CheckoutResult{
				Context: s.buildOrderContext(ctx, conv, draft),
				Message: reason,
			}
			if options.CODPolicy.RequireDeposit {
				result.Handover = true
				result.HandoverReason = "Cash-on-delivery checkout requires an upfront deposit that is not supported in this flow."
			} else {
				result.Message += "\n\n" + assistant.CheckoutChoiceText(draft, options)
			}
			return result, nil
		}

		fingerprint, err := codConfirmationFingerprint(options.CODPolicy, draft.TotalMinor, deliveryContext.CODZoneID)
		if err != nil {
			return nil, fmt.Errorf("fingerprint cash-on-delivery terms: %w", err)
		}
		if !draft.CODConfirmationPending ||
			draft.CODConfirmationFingerprint != fingerprint ||
			!assistant.IsExplicitCODConfirmation(req.ConfirmationText) {
			draft.CODConfirmationPending = true
			draft.CODConfirmationFingerprint = fingerprint
			if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
				return nil, err
			}
			return &assistant.CheckoutResult{
				Context: s.buildOrderContext(ctx, conv, draft),
				Message: cashOnDeliveryConfirmationText(draft, options),
			}, nil
		}
		draft.CODConfirmationPending = false
		draft.CODConfirmationFingerprint = ""
	} else {
		draft.CODConfirmationPending = false
		draft.CODConfirmationFingerprint = ""
	}

	// A hosted card checkout rejects a payment without a payer email, so settle it before an
	// order (and a payable link) exists.
	receiptEmail := ""
	if method == checkoutMethodCard {
		// Card checkout needs a payer email. Ask for it (and validate + save
		// it) before any order or payment link is created, mirroring the name
		// gate above. The draft and pending order are untouched while we wait.
		if result, blocked, err := s.ensureCustomerEmail(ctx, conv, req); err != nil {
			return nil, err
		} else if blocked {
			if result != nil {
				result.Context = current
			}
			return result, nil
		}
		receiptEmail = s.paymentReceiptEmail(ctx, conv)
		if receiptEmail == "" {
			return &assistant.CheckoutResult{
				Context:        current,
				Message:        "I need an email address to create the secure payment link. Let me connect you with the store owner so they can add one.",
				Handover:       true,
				HandoverReason: "No customer or store email is available for the card payment receipt.",
			}, nil
		}
	}

	// Price the destination again with the live Hub config. A changed fee must
	// be confirmed by the customer before any money is taken.
	var acceptedQuote *deliveryhub.CheckoutQuote
	quoteChanged := false
	if fulfillmentMode == "delivery" && s.deliveryHubQuote != nil && draft.Delivery != nil && validCoordinates(draft.Delivery.Latitude, draft.Delivery.Longitude) {
		live := s.checkoutQuote(ctx, req.BusinessID, draft)
		if live == nil || !live.OK {
			message := "Delivery is not available for this address right now. Choose another address or pick up instead."
			if live != nil && live.Message != "" {
				message = live.Message
			}
			return &assistant.CheckoutResult{Context: current, Message: message}, nil
		}
		if req.QuoteHash != "" && live.InputsHash != "" && req.QuoteHash != live.InputsHash {
			quoteChanged = true
		}
		acceptedQuote = live
		draft.ShippingFeeMinor = live.FeeMinor
		draft.Recalculate(draft.Currency)
	}
	if quoteChanged {
		if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
			return nil, err
		}
		return &assistant.CheckoutResult{
			Context: s.buildOrderContext(ctx, conv, draft),
			Message: fmt.Sprintf("The delivery fee changed to %s. Your new total is %s. Confirm the new price to continue.",
				assistant.FormatMoney(draft.ShippingFeeMinor, draft.Currency),
				assistant.FormatMoney(draft.TotalMinor, draft.Currency)),
		}, nil
	}

	order, err := s.ensurePendingOrder(ctx, conv, draft, method)
	if err != nil {
		return nil, err
	}
	if acceptedQuote != nil && s.deliveryHubQuote != nil {
		var addressID *uuid.UUID
		if draft.Delivery.AddressID != uuid.Nil {
			addressID = &draft.Delivery.AddressID
		}
		accepted, err := s.deliveryHubQuote.AcceptCheckoutQuote(ctx, req.BusinessID, order.ID, addressID,
			deliveryhub.Point{Lat: draft.Delivery.Latitude, Lng: draft.Delivery.Longitude},
			draft.SubtotalMinor-draft.DiscountMinor, req.QuoteHash)
		if err != nil {
			var stale *deliveryhub.StaleQuoteError
			if errors.As(err, &stale) && stale.Fresh != nil {
				draft.ShippingFeeMinor = stale.Fresh.FeeMinor
				draft.Recalculate(draft.Currency)
				if saveErr := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), &order.ID); saveErr != nil {
					return nil, saveErr
				}
				message := fmt.Sprintf("The delivery fee changed to %s. Your new total is %s. Confirm the new price to continue.",
					assistant.FormatMoney(stale.Fresh.FeeMinor, draft.Currency),
					assistant.FormatMoney(draft.TotalMinor, draft.Currency))
				return &assistant.CheckoutResult{Context: s.buildOrderContext(ctx, conv, draft), Message: message}, nil
			}
			return nil, err
		}
		if order, err = s.orderGateway.SyncDeliveryFee(ctx, req.BusinessID, order.ID, accepted.FeeMinor); err != nil {
			return nil, err
		}
	}

	// Capture the previous link and totals before the order overwrites them, so
	// a retry of the same pending order can reuse its existing payment link.
	previousOrderNumber := draft.OrderNumber
	previousTotal := draft.TotalMinor
	existingLink := strings.TrimSpace(draft.PaymentLink)

	// The order owns the money. Copy its authoritative amounts back onto the
	// draft so the next turn shows the same numbers the customer was charged.
	draft.OrderNumber = order.OrderNumber
	draft.Currency = order.Currency
	draft.SubtotalMinor = order.Subtotal
	draft.DiscountMinor = order.Discount
	draft.ShippingFeeMinor = order.DeliveryFee
	draft.TotalMinor = order.Total
	draft.CheckoutMethod = method
	draft.PaymentLink = ""
	draft.AwaitingReceipt = false

	// Link the pending order to the conversation before any provider call or
	// customer message. If the payment link call fails, the retry must reuse
	// this order instead of creating a duplicate unlinked order.
	conv.ActiveOrderID = &order.ID
	if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), &order.ID); err != nil {
		return nil, err
	}

	var message string
	switch method {
	case checkoutMethodBankTransfer:
		draft.AwaitingReceipt = true
		message = bankTransferInstructions(order, bank)
	case checkoutMethodCard:
		if s.paymentGateway == nil {
			return nil, fmt.Errorf("payment gateway is not configured")
		}
		// Reuse the stored link for the same pending order and total. A retried
		// checkout or a double click must never create a second payment link
		// (and a second payable transaction) for the same order.
		link := ""
		if existingLink != "" && previousOrderNumber == order.OrderNumber && previousTotal == order.Total {
			link = existingLink
		}
		if link == "" {
			created, err := s.paymentGateway.CreateStorePaymentLink(ctx, req.BusinessID, assistant.PaymentLinkRequest{
				AmountMinor:   order.Total,
				Currency:      order.Currency,
				Reference:     order.OrderNumber,
				Description:   "Order " + order.OrderNumber,
				CustomerName:  req.CustomerName,
				CustomerPhone: req.CustomerPhone,
				CustomerEmail: receiptEmail,
			})
			if err != nil {
				// Never fall back to an unverified payment destination. A human
				// takes over; the retry reuses the linked pending order.
				return &assistant.CheckoutResult{
					Context:        current,
					Message:        "I couldn't create a secure payment link for this order. Let me connect you with the store owner to finish payment.",
					Handover:       true,
					HandoverReason: "Could not create a card payment link for order " + order.OrderNumber,
				}, nil
			}
			link = created
		}
		draft.PaymentLink = link
		message = cardPaymentInstructions(order, link)
	case checkoutMethodCOD:
		message = cashOnDeliveryInstructions(order)
		if err := s.confirmCODFulfillmentAfterCheckout(ctx, conv, draft, order); err != nil {
			return nil, fmt.Errorf("create COD fulfillment: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported checkout method: %s", method)
	}

	if err := repo.SaveDraftOrder(ctx, req.BusinessID, conv.ID, encodeDraftOrder(draft), &order.ID); err != nil {
		return nil, err
	}
	return &assistant.CheckoutResult{
		Context: &assistant.OrderContext{
			Draft:       draft,
			Payment:     options,
			ActiveOrder: orderSummary(order),
		},
		Message: message,
	}, nil
}

func codConfirmationFingerprint(policy assistant.CODPolicy, totalMinor int64, zoneID string) (string, error) {
	raw, err := json.Marshal(policy)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%s", raw, totalMinor, zoneID)))
	return hex.EncodeToString(sum[:]), nil
}

func cashOnDeliveryConfirmationText(draft assistant.DraftOrder, options assistant.PaymentOptions) string {
	currency := draft.Currency
	if currency == "" {
		currency = "NGN"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Cash on delivery is available for this order. Your total is %s.", assistant.FormatMoney(draft.TotalMinor, currency))
	if options.CODPolicy.MaxAmountMinor > 0 {
		fmt.Fprintf(&b, "\nThe store's COD maximum is %s.", assistant.FormatMoney(options.CODPolicy.MaxAmountMinor, currency))
	}
	if len(options.CODPolicy.AllowedZones) > 0 {
		b.WriteString("\nCOD is available in: " + strings.Join(options.CODPolicy.AllowedZones, ", ") + ".")
	}
	if options.CODPolicy.RestrictRepeatCancel {
		b.WriteString("\nCOD eligibility is restricted for customers with a previous cancelled order.")
	}
	b.WriteString("\n\nDo you agree to these terms and want me to place the order? Reply YES to confirm.")
	return b.String()
}

// ensurePendingOrder reuses the conversation's pending order (repricing its
// items) or creates a new WhatsApp order.
func (s *Service) ensurePendingOrder(ctx context.Context, conv *Conversation, draft assistant.DraftOrder, method string) (*orders.Order, error) {
	if s.orderGateway == nil {
		return nil, fmt.Errorf("order service is not configured")
	}
	items := orderItemDTOs(draft.Items)

	if conv.ActiveOrderID != nil {
		existing, err := s.orderGateway.GetOrder(ctx, conv.BusinessID, *conv.ActiveOrderID)
		if err == nil && existing != nil &&
			existing.PaymentStatus == orders.PaymentStatusPending &&
			existing.OrderStatus != orders.OrderStatusCancelled {
			return s.orderGateway.UpdatePendingOrderItems(
				ctx, conv.BusinessID, existing.ID, items,
				draft.DiscountMinor, draft.ShippingFeeMinor, 0, method,
			)
		}
	}

	return s.orderGateway.CreateOrder(ctx, conv.BusinessID, orders.CreateOrderDTO{
		CustomerID:     conv.CustomerID,
		Currency:       draft.Currency,
		Discount:       draft.DiscountMinor,
		DeliveryFee:    draft.ShippingFeeMinor,
		Source:         "whatsapp",
		PaymentMethod:  method,
		ConversationID: &conv.ID,
		Items:          items,
	})
}

func orderItemDTOs(items []assistant.DraftItem) []orders.CreateOrderItemDTO {
	out := make([]orders.CreateOrderItemDTO, 0, len(items))
	for _, item := range items {
		productID := item.ProductID
		variantID := item.VariantID
		sku := item.SKU
		variantName := item.VariantName
		out = append(out, orders.CreateOrderItemDTO{
			ProductID:   &productID,
			VariantID:   &variantID,
			ProductName: item.Title,
			SKU:         &sku,
			VariantName: &variantName,
			Quantity:    item.Quantity,
			UnitPrice:   item.UnitPriceMinor,
		})
	}
	return out
}

func orderSummary(order *orders.Order) *assistant.OrderSummary {
	if order == nil {
		return nil
	}
	return &assistant.OrderSummary{
		ID:            order.ID,
		OrderNumber:   order.OrderNumber,
		PaymentStatus: string(order.PaymentStatus),
		OrderStatus:   string(order.OrderStatus),
		TotalMinor:    order.Total,
	}
}

func bankTransferInstructions(order *orders.Order, bank assistant.BankDetails) string {
	money := assistant.FormatMoney(order.Total, order.Currency)
	var b strings.Builder
	fmt.Fprintf(&b, "Order %s is ready. Total: %s.\n\n", order.OrderNumber, money)
	b.WriteString("Please transfer to:\n")
	if bank.BankName != "" {
		fmt.Fprintf(&b, "Bank: %s\n", bank.BankName)
	}
	fmt.Fprintf(&b, "Account number: %s\n", bank.AccountNumber)
	fmt.Fprintf(&b, "Account name: %s\n", bank.AccountName)
	fmt.Fprintf(&b, "\nUse %s as the transfer reference, then send your payment receipt here so we can confirm it.", order.OrderNumber)
	return b.String()
}

func cardPaymentInstructions(order *orders.Order, link string) string {
	money := assistant.FormatMoney(order.Total, order.Currency)
	return fmt.Sprintf("Order %s is ready. Total: %s.\n\nPay securely here: %s\n\nYour order is confirmed as paid automatically once the payment completes.",
		order.OrderNumber, money, link)
}

func cashOnDeliveryInstructions(order *orders.Order) string {
	money := assistant.FormatMoney(order.Total, order.Currency)
	return fmt.Sprintf("Order %s is ready. Total: %s.\n\nYou'll pay on delivery. We'll message you when it's on the way.",
		order.OrderNumber, money)
}

func variantNameFromOptions(raw models.JSONB) string {
	if len(raw) == 0 {
		return ""
	}
	var options map[string]any
	if err := json.Unmarshal(raw, &options); err != nil || len(options) == 0 {
		return ""
	}
	keys := make([]string, 0, len(options))
	for key := range options {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := strings.TrimSpace(fmt.Sprint(options[key]))
		if value == "" {
			continue
		}
		parts = append(parts, value)
	}
	return strings.Join(parts, " / ")
}

// paidOrderMatchesDraft reports whether the paid order holds exactly the lines
// in the current cart, matched by variant and quantity. It is used to tell a
// repeat checkout of the same cart apart from a genuinely new order.
func paidOrderMatchesDraft(order *orders.Order, draft assistant.DraftOrder) bool {
	if order == nil || len(order.Items) != len(draft.Items) {
		return false
	}
	remaining := make(map[uuid.UUID]int, len(order.Items))
	for _, item := range order.Items {
		if item.VariantID == nil {
			return false
		}
		remaining[*item.VariantID] += item.Quantity
	}
	for _, item := range draft.Items {
		quantity, ok := remaining[item.VariantID]
		if !ok || quantity != item.Quantity {
			return false
		}
		delete(remaining, item.VariantID)
	}
	return len(remaining) == 0
}
