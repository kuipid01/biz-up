package conversations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

// CheckoutView is what the secure delivery page needs: the cart, the fee, the
// saved addresses and the customer details to prefill.
type CheckoutView struct {
	BusinessName     string                     `json:"business_name"`
	Currency         string                     `json:"currency"`
	Items            []CheckoutViewItem         `json:"items"`
	SubtotalMinor    int64                      `json:"subtotal_minor"`
	DiscountMinor    int64                      `json:"discount_minor"`
	DeliveryFeeMinor int64                      `json:"delivery_fee_minor"`
	TotalMinor       int64                      `json:"total_minor"`
	DeliveryRequired bool                       `json:"delivery_required"`
	DeliveryAddress  *assistant.DeliveryAddress `json:"delivery_address,omitempty"`
	SavedAddresses   []CheckoutSavedAddress     `json:"saved_addresses"`
	PaymentMethods   []string                   `json:"payment_methods"`
	OrderNumber      string                     `json:"order_number,omitempty"`
	Paid             bool                       `json:"paid"`
	CustomerName     string                     `json:"customer_name,omitempty"`
	CustomerPhone    string                     `json:"customer_phone,omitempty"`
	Quote            *deliveryhub.CheckoutQuote `json:"quote,omitempty"`
	Mode             string                     `json:"mode,omitempty"`
	FulfillmentMode  string                     `json:"fulfillment_mode,omitempty"`
	DeliveryAllowed  bool                       `json:"delivery_allowed"`
	PickupAllowed    bool                       `json:"pickup_allowed"`
}

type CheckoutViewItem struct {
	Title          string `json:"title"`
	VariantName    string `json:"variant_name,omitempty"`
	Quantity       int    `json:"quantity"`
	UnitPriceMinor int64  `json:"unit_price_minor"`
	TotalMinor     int64  `json:"total_minor"`
}

type CheckoutSavedAddress struct {
	ID         string     `json:"id"`
	Label      string     `json:"label,omitempty"`
	Recipient  string     `json:"recipient,omitempty"`
	Phone      string     `json:"phone,omitempty"`
	Line1      string     `json:"line1"`
	Line2      string     `json:"line2,omitempty"`
	City       string     `json:"city,omitempty"`
	State      string     `json:"state,omitempty"`
	Country    string     `json:"country,omitempty"`
	PostalCode string     `json:"postal_code,omitempty"`
	Latitude   *float64   `json:"latitude,omitempty"`
	Longitude  *float64   `json:"longitude,omitempty"`
	Landmark   string     `json:"landmark,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	IsDefault  bool       `json:"is_default"`
}

// SaveDeliveryAddressInput is submitted by the map page after the customer
// drops a pin or picks a saved address.
type SaveDeliveryAddressInput struct {
	AddressID        string  `json:"address_id,omitempty"`
	Label            string  `json:"label,omitempty"`
	Recipient        string  `json:"recipient,omitempty"`
	Phone            string  `json:"phone,omitempty"`
	Line1            string  `json:"line1"`
	Line2            string  `json:"line2,omitempty"`
	City             string  `json:"city,omitempty"`
	State            string  `json:"state,omitempty"`
	Country          string  `json:"country,omitempty"`
	PostalCode       string  `json:"postal_code,omitempty"`
	Latitude         float64 `json:"latitude,omitempty"`
	Longitude        float64 `json:"longitude,omitempty"`
	Landmark         string  `json:"landmark,omitempty"`
	SaveToProfile    *bool   `json:"save_to_profile,omitempty"`
	SaveMode         string  `json:"save_mode,omitempty"`
	ReplaceAddressID string  `json:"replace_address_id,omitempty"`
}

// QuoteDeliveryInput asks for the fee for a destination before it is saved.
type QuoteDeliveryInput struct {
	City      string  `json:"city"`
	State     string  `json:"state"`
	Country   string  `json:"country"`
	Latitude  float64 `json:"latitude,omitempty"`
	Longitude float64 `json:"longitude,omitempty"`
	Mode      string  `json:"mode,omitempty"`
}

// CheckoutView loads the cart and delivery state for the secure page.
func (s *Service) CheckoutView(ctx context.Context, conv *Conversation) (*CheckoutView, error) {
	draft := decodeDraftOrder(conv.DraftOrder)
	currency := s.businessCurrency(ctx, conv.BusinessID)
	if currency == "" {
		currency = draft.Currency
	}
	draft.Recalculate(currency)

	business, err := s.repo.GetBusiness(ctx, conv.BusinessID)
	if err != nil {
		return nil, err
	}
	quote := s.deliveryQuote(ctx, conv.BusinessID, draft)
	fulfillmentMode := draft.FulfillmentMode
	if fulfillmentMode == "" {
		fulfillmentMode = "delivery"
	}
	var liveQuote *deliveryhub.CheckoutQuote
	var options *deliveryhub.CheckoutOptions
	if s.deliveryHubQuote != nil {
		loaded, err := s.deliveryHubQuote.Options(ctx, conv.BusinessID)
		if err != nil {
			return nil, fmt.Errorf("load Delivery Hub checkout options: %w", err)
		}
		options = loaded
	}
	if options != nil && !options.DeliveryAllowed && options.PickupAllowed {
		fulfillmentMode = "pickup"
	}
	deliveryRequired := quote.Required && fulfillmentMode != "pickup"
	feeMinor := int64(0)
	if fulfillmentMode == "pickup" {
		liveQuote = deliveryhub.PickupQuote(currency)
	} else {
		liveQuote = s.checkoutQuote(ctx, conv.BusinessID, draft)
		if liveQuote != nil && liveQuote.OK {
			feeMinor = liveQuote.FeeMinor
		}
	}

	view := &CheckoutView{
		Currency:         currency,
		DeliveryRequired: deliveryRequired,
		Items:            make([]CheckoutViewItem, 0, len(draft.Items)),
		SubtotalMinor:    draft.SubtotalMinor,
		DiscountMinor:    draft.DiscountMinor,
		DeliveryFeeMinor: feeMinor,
		TotalMinor:       draft.SubtotalMinor - draft.DiscountMinor + feeMinor,
		DeliveryAddress:  draft.Delivery,
		PaymentMethods:   s.paymentOptions(ctx, conv.BusinessID).AvailableMethods(),
		Quote:            liveQuote,
		FulfillmentMode:  fulfillmentMode,
	}
	if options != nil {
		view.Mode = string(options.Mode)
		view.DeliveryAllowed = options.DeliveryAllowed
		view.PickupAllowed = options.PickupAllowed
	}
	if business != nil {
		view.BusinessName = business.Name
	}
	for _, item := range draft.Items {
		view.Items = append(view.Items, CheckoutViewItem{
			Title: item.Title, VariantName: item.VariantName, Quantity: item.Quantity,
			UnitPriceMinor: item.UnitPriceMinor,
			TotalMinor:     int64(item.Quantity) * item.UnitPriceMinor,
		})
	}

	if conv.ActiveOrderID != nil && s.orderGateway != nil {
		if order, err := s.orderGateway.GetOrder(ctx, conv.BusinessID, *conv.ActiveOrderID); err == nil && order != nil {
			view.OrderNumber = order.OrderNumber
			view.Paid = order.PaymentStatus == orders.PaymentStatusPaid
			if view.Paid {
				view.DiscountMinor = order.Discount
				view.DeliveryFeeMinor = order.DeliveryFee
				view.TotalMinor = order.Total
			}
		}
	}

	if conv.Customer != nil {
		view.CustomerName = customerDisplayName(conv.Customer)
		if conv.Customer.Phone != nil {
			view.CustomerPhone = strings.TrimSpace(*conv.Customer.Phone)
		}
	}

	if s.customerAddresses != nil && conv.CustomerID != nil {
		rows, err := s.customerAddresses.ListAddresses(ctx, conv.BusinessID, *conv.CustomerID)
		if err == nil {
			for _, row := range rows {
				view.SavedAddresses = append(view.SavedAddresses, CheckoutSavedAddress{
					ID: row.ID.String(), Label: row.Label, Recipient: row.Recipient,
					Phone: trimmedStringPtr(row.Phone), Line1: row.AddressLine1,
					Line2: trimmedStringPtr(row.AddressLine2), City: row.City, State: row.State,
					Country: row.Country, PostalCode: trimmedStringPtr(row.PostalCode),
					Latitude: row.Latitude, Longitude: row.Longitude,
					Landmark: row.Landmark, LastUsedAt: row.LastUsedAt,
					IsDefault: row.IsDefault,
				})
			}
		}
	}
	if view.SavedAddresses == nil {
		view.SavedAddresses = []CheckoutSavedAddress{}
	}
	if view.PaymentMethods == nil {
		view.PaymentMethods = []string{}
	}
	return view, nil
}

// QuoteDelivery prices a destination without saving it, so the page can update
// the fee as the pin moves.
func (s *Service) QuoteDelivery(ctx context.Context, conv *Conversation, input QuoteDeliveryInput) (*deliveryhub.CheckoutQuote, error) {
	draft := decodeDraftOrder(conv.DraftOrder)
	currency := s.businessCurrency(ctx, conv.BusinessID)
	if currency == "" {
		currency = draft.Currency
	}
	if strings.EqualFold(strings.TrimSpace(input.Mode), "pickup") {
		return deliveryhub.PickupQuote(currency), nil
	}
	if !validCoordinates(input.Latitude, input.Longitude) {
		return &deliveryhub.CheckoutQuote{
			OK:       false,
			Currency: currency,
			Code:     deliveryhub.CodeInvalidAddress,
			Message:  "Choose an exact location on the map to get a delivery price.",
		}, nil
	}
	if s.deliveryHubQuote == nil {
		return &deliveryhub.CheckoutQuote{
			OK:       false,
			Currency: currency,
			Code:     deliveryhub.CodeDeliveryOff,
			Message:  "Delivery pricing is unavailable for this store right now.",
		}, nil
	}
	return s.deliveryHubQuote.OfferCheckoutQuote(ctx, conv.BusinessID,
		deliveryhub.Point{Lat: input.Latitude, Lng: input.Longitude},
		draft.SubtotalMinor-draft.DiscountMinor)
}

func validCoordinates(lat, lng float64) bool {
	return lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180 && !(lat == 0 && lng == 0)
}

// checkoutQuote returns the live Hub quote for the draft destination, or nil
// when there is no pin yet.
func (s *Service) checkoutQuote(ctx context.Context, businessID uuid.UUID, draft assistant.DraftOrder) *deliveryhub.CheckoutQuote {
	if s.deliveryHubQuote == nil || draft.Delivery == nil {
		return nil
	}
	if !validCoordinates(draft.Delivery.Latitude, draft.Delivery.Longitude) {
		return nil
	}
	quote, err := s.deliveryHubQuote.CheckoutQuote(ctx, businessID,
		deliveryhub.Point{Lat: draft.Delivery.Latitude, Lng: draft.Delivery.Longitude},
		draft.SubtotalMinor-draft.DiscountMinor)
	if err != nil {
		return nil
	}
	return quote
}

// SaveDeliveryAddress stores the chosen address, prices delivery and keeps the
// conversation informed on both surfaces. It runs under the conversation lock
// so it cannot overwrite a checkout that is repricing the same draft.
func (s *Service) SaveDeliveryAddress(ctx context.Context, conv *Conversation, input SaveDeliveryAddressInput) (*CheckoutView, error) {
	if conv == nil {
		return nil, fmt.Errorf("conversation is required")
	}
	var view *CheckoutView
	err := s.withConversationTurn(ctx, conv.BusinessID, conv.ID, func(lockedCtx context.Context) error {
		current, err := s.freshConversation(lockedCtx, conv.BusinessID, conv.ID)
		if err != nil {
			return err
		}
		view, err = s.saveDeliveryAddressLocked(lockedCtx, current, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	return view, nil
}

func (s *Service) saveDeliveryAddressLocked(ctx context.Context, conv *Conversation, input SaveDeliveryAddressInput) (*CheckoutView, error) {
	if conv.CustomerID == nil {
		return nil, fmt.Errorf("this conversation has no customer profile to attach an address to")
	}
	if strings.TrimSpace(input.Line1) == "" {
		return nil, fmt.Errorf("a street address is required")
	}
	if !validCoordinates(input.Latitude, input.Longitude) {
		return nil, fmt.Errorf("choose an exact location on the map before continuing")
	}
	if s.customerAddresses == nil {
		return nil, fmt.Errorf("customer addresses are not configured")
	}

	var chosen *customers.CustomerAddress
	if id := strings.TrimSpace(input.AddressID); id != "" {
		addressID, err := uuid.Parse(id)
		if err != nil {
			return nil, fmt.Errorf("invalid address")
		}
		rows, err := s.customerAddresses.ListAddresses(ctx, conv.BusinessID, *conv.CustomerID)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].ID == addressID {
				chosen = &rows[i]
				break
			}
		}
		if chosen == nil {
			return nil, fmt.Errorf("that saved address is no longer available")
		}
		if err := s.customerAddresses.TouchAddress(ctx, conv.BusinessID, *conv.CustomerID, chosen.ID); err != nil {
			// The address is still usable even if the touch failed.
			_ = err
		}
	}

	if chosen == nil {
		save := input.SaveToProfile == nil || *input.SaveToProfile
		switch strings.ToLower(strings.TrimSpace(input.SaveMode)) {
		case "once":
			save = false
		case "new", "replace":
			save = true
		}
		if save {
			recipient := strings.TrimSpace(input.Recipient)
			if recipient == "" {
				recipient = customerDisplayName(conv.Customer)
			}
			country := strings.TrimSpace(input.Country)
			if country == "" {
				country = s.businessCountry(ctx, conv.BusinessID)
			}
			phone := strings.TrimSpace(input.Phone)
			var phonePtr *string
			if phone != "" {
				phonePtr = &phone
			}
			// Only the first address becomes the default; a replacement takes
			// over the old address's place.
			isDefault := strings.EqualFold(strings.TrimSpace(input.SaveMode), "replace")
			if existing, listErr := s.customerAddresses.ListAddresses(ctx, conv.BusinessID, *conv.CustomerID); listErr == nil {
				isDefault = isDefault || len(existing) == 0
			}
			var latitude, longitude *float64
			if validCoordinates(input.Latitude, input.Longitude) {
				latitude, longitude = &input.Latitude, &input.Longitude
			}
			created, err := s.customerAddresses.CreateAddress(ctx, conv.BusinessID, *conv.CustomerID, customers.CreateAddressDTO{
				Label:        strings.TrimSpace(input.Label),
				Recipient:    recipient,
				Phone:        phonePtr,
				AddressLine1: strings.TrimSpace(input.Line1),
				AddressLine2: optionalString(input.Line2),
				City:         strings.TrimSpace(input.City),
				State:        strings.TrimSpace(input.State),
				Country:      country,
				PostalCode:   optionalString(input.PostalCode),
				Latitude:     latitude,
				Longitude:    longitude,
				Landmark:     strings.TrimSpace(input.Landmark),
				IsDefault:    isDefault,
			})
			if err != nil {
				return nil, err
			}
			if strings.EqualFold(strings.TrimSpace(input.SaveMode), "replace") {
				if oldID, parseErr := uuid.Parse(strings.TrimSpace(input.ReplaceAddressID)); parseErr == nil && oldID != created.ID {
					_ = s.customerAddresses.DeleteAddress(ctx, conv.BusinessID, *conv.CustomerID, oldID)
				}
			}
			chosen = created
		}
	}

	address := &assistant.DeliveryAddress{
		Label:      strings.TrimSpace(input.Label),
		Recipient:  strings.TrimSpace(input.Recipient),
		Phone:      strings.TrimSpace(input.Phone),
		Line1:      strings.TrimSpace(input.Line1),
		Line2:      strings.TrimSpace(input.Line2),
		City:       strings.TrimSpace(input.City),
		State:      strings.TrimSpace(input.State),
		Country:    strings.TrimSpace(input.Country),
		PostalCode: strings.TrimSpace(input.PostalCode),
		Latitude:   input.Latitude,
		Longitude:  input.Longitude,
		Confirmed:  true,
	}
	if address.Line2 == "" {
		address.Line2 = strings.TrimSpace(input.Landmark)
	}
	if chosen != nil {
		address.AddressID = chosen.ID
		address.Label = chosen.Label
		address.Recipient = chosen.Recipient
		address.Phone = trimmedStringPtr(chosen.Phone)
		address.Line1 = chosen.AddressLine1
		address.Line2 = trimmedStringPtr(chosen.AddressLine2)
		if address.Line2 == "" {
			address.Line2 = chosen.Landmark
		}
		address.City = chosen.City
		address.State = chosen.State
		address.Country = chosen.Country
		address.PostalCode = trimmedStringPtr(chosen.PostalCode)
		if chosen.Latitude != nil && chosen.Longitude != nil {
			address.Latitude = *chosen.Latitude
			address.Longitude = *chosen.Longitude
		}
	}
	if address.Recipient == "" && conv.Customer != nil {
		address.Recipient = customerDisplayName(conv.Customer)
	}
	if address.Phone == "" && conv.Customer != nil && conv.Customer.Phone != nil {
		address.Phone = strings.TrimSpace(*conv.Customer.Phone)
	}
	if address.Country == "" {
		address.Country = s.businessCountry(ctx, conv.BusinessID)
	}

	draft := decodeDraftOrder(conv.DraftOrder)
	draft.Delivery = address
	draft.FulfillmentMode = "delivery"
	currency := s.businessCurrency(ctx, conv.BusinessID)
	if currency == "" {
		currency = draft.Currency
	}
	draft.Currency = currency
	if s.deliveryHubQuote != nil {
		quote := s.checkoutQuote(ctx, conv.BusinessID, draft)
		if quote != nil && quote.OK {
			draft.ShippingFeeMinor = quote.FeeMinor
		} else {
			draft.ShippingFeeMinor = 0
		}
	} else {
		draft.ShippingFeeMinor = 0
	}
	draft.Recalculate(currency)

	repo, ok := s.checkoutRepository()
	if !ok {
		return nil, fmt.Errorf("conversation repository does not support draft orders")
	}
	if err := repo.SaveDraftOrder(ctx, conv.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
		return nil, err
	}

	updatedConversation := *conv
	updatedConversation.DraftOrder = encodeDraftOrder(draft)
	view, err := s.CheckoutView(ctx, &updatedConversation)
	if err != nil {
		return nil, err
	}

	// Keep both surfaces in sync: the web page shows the new total and the
	// WhatsApp thread receives the same confirmation.
	// A merchant who took over stays in control of the thread; the page still
	// shows the saved address and the new total.
	if conv.Status == ConversationStatusAssistant {
		message := fmt.Sprintf("Delivery address saved:\n%s\n\nDelivery fee: %s\nTotal: %s",
			address.OneLine(),
			assistant.FormatMoney(draft.ShippingFeeMinor, currency),
			assistant.FormatMoney(draft.TotalMinor, currency))
		if _, err := s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
			BusinessID:     conv.BusinessID,
			ConversationID: conv.ID,
			Text:           message,
		}); err != nil {
			// The address is already saved; a messaging failure must not lose it.
			return view, nil
		}
	}
	return view, nil
}

// RunWebCheckout runs the same checkout the assistant uses, from the secure
// page, and posts the resulting payment instructions to the conversation.
// It holds the conversation lock and reloads the conversation inside the lock,
// so a double click or a race with an assistant turn cannot create two orders
// or two payment links.
func (s *Service) RunWebCheckout(ctx context.Context, conv *Conversation, method, fulfillmentMode, quoteHash string) (string, bool, error) {
	if conv == nil {
		return "", false, fmt.Errorf("conversation is required")
	}
	var message string
	var handover bool
	err := s.withConversationTurn(ctx, conv.BusinessID, conv.ID, func(lockedCtx context.Context) error {
		current, err := s.freshConversation(lockedCtx, conv.BusinessID, conv.ID)
		if err != nil {
			return err
		}
		name, phone := "", ""
		if current.Customer != nil {
			name = customerDisplayName(current.Customer)
			if current.Customer.Phone != nil {
				phone = strings.TrimSpace(*current.Customer.Phone)
			}
		}
		result, err := s.checkout(lockedCtx, assistant.CheckoutRequest{
			BusinessID:      current.BusinessID,
			ConversationID:  current.ID,
			Method:          method,
			FulfillmentMode: fulfillmentMode,
			QuoteHash:       quoteHash,
			CustomerName:    name,
			CustomerPhone:   phone,
		})
		if err != nil {
			return err
		}
		if result == nil {
			return nil
		}
		message = result.Message

		if result.Handover {
			handover = true
			if _, err := s.AssistantStore().HandoverToHuman(lockedCtx, assistant.HandoverRequest{
				BusinessID: current.BusinessID, ConversationID: current.ID,
				Reason: result.HandoverReason, ReplyText: result.Message,
			}); err != nil {
				return err
			}
			return nil
		}

		// Do not pull a conversation a merchant has taken over back to the
		// assistant; the page still shows the payment instructions.
		if strings.TrimSpace(result.Message) != "" && current.Status == ConversationStatusAssistant {
			if _, err := s.AssistantStore().SendAssistantReply(lockedCtx, assistant.ReplyRequest{
				BusinessID: current.BusinessID, ConversationID: current.ID, Text: result.Message,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return message, handover, err
	}
	return message, handover, nil
}

func (s *Service) businessCountry(ctx context.Context, businessID uuid.UUID) string {
	business, err := s.repo.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return ""
	}
	return strings.TrimSpace(business.Country)
}

func optionalString(value string) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
