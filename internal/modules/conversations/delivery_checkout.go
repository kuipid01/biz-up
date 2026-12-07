package conversations

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

// CheckoutView is what the secure delivery page needs: the cart, the fee, the
// saved addresses and the customer details to prefill.
type CheckoutView struct {
	BusinessName     string                     `json:"business_name"`
	Currency         string                     `json:"currency"`
	Items            []CheckoutViewItem         `json:"items"`
	SubtotalMinor    int64                      `json:"subtotal_minor"`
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
}

type CheckoutViewItem struct {
	Title          string `json:"title"`
	VariantName    string `json:"variant_name,omitempty"`
	Quantity       int    `json:"quantity"`
	UnitPriceMinor int64  `json:"unit_price_minor"`
	TotalMinor     int64  `json:"total_minor"`
}

type CheckoutSavedAddress struct {
	ID         string `json:"id"`
	Label      string `json:"label,omitempty"`
	Recipient  string `json:"recipient,omitempty"`
	Phone      string `json:"phone,omitempty"`
	Line1      string `json:"line1"`
	Line2      string `json:"line2,omitempty"`
	City       string `json:"city,omitempty"`
	State      string `json:"state,omitempty"`
	Country    string `json:"country,omitempty"`
	PostalCode string `json:"postal_code,omitempty"`
	IsDefault  bool   `json:"is_default"`
}

// SaveDeliveryAddressInput is submitted by the map page after the customer
// drops a pin or picks a saved address.
type SaveDeliveryAddressInput struct {
	AddressID     string  `json:"address_id,omitempty"`
	Label         string  `json:"label,omitempty"`
	Recipient     string  `json:"recipient,omitempty"`
	Phone         string  `json:"phone,omitempty"`
	Line1         string  `json:"line1"`
	Line2         string  `json:"line2,omitempty"`
	City          string  `json:"city,omitempty"`
	State         string  `json:"state,omitempty"`
	Country       string  `json:"country,omitempty"`
	PostalCode    string  `json:"postal_code,omitempty"`
	Latitude      float64 `json:"latitude,omitempty"`
	Longitude     float64 `json:"longitude,omitempty"`
	SaveToProfile *bool   `json:"save_to_profile,omitempty"`
}

// QuoteDeliveryInput asks for the fee for a destination before it is saved.
type QuoteDeliveryInput struct {
	City    string `json:"city"`
	State   string `json:"state"`
	Country string `json:"country"`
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

	view := &CheckoutView{
		Currency:         currency,
		DeliveryRequired: quote.Required,
		Items:            make([]CheckoutViewItem, 0, len(draft.Items)),
		SubtotalMinor:    draft.SubtotalMinor,
		DeliveryFeeMinor: draft.ShippingFeeMinor,
		TotalMinor:       draft.TotalMinor,
		DeliveryAddress:  draft.Delivery,
		PaymentMethods:   s.paymentOptions(ctx, conv.BusinessID).AvailableMethods(),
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
func (s *Service) QuoteDelivery(ctx context.Context, conv *Conversation, input QuoteDeliveryInput) (*assistant.DeliveryQuote, error) {
	draft := decodeDraftOrder(conv.DraftOrder)
	temp := draft
	temp.Delivery = &assistant.DeliveryAddress{
		Country: strings.TrimSpace(input.Country),
		State:   strings.TrimSpace(input.State),
		City:    strings.TrimSpace(input.City),
	}
	quote := s.deliveryQuote(ctx, conv.BusinessID, temp)
	return &quote, nil
}

// SaveDeliveryAddress stores the chosen address, prices delivery and keeps the
// conversation informed on both surfaces.
func (s *Service) SaveDeliveryAddress(ctx context.Context, conv *Conversation, input SaveDeliveryAddressInput) (*CheckoutView, error) {
	if conv.CustomerID == nil {
		return nil, fmt.Errorf("this conversation has no customer profile to attach an address to")
	}
	if strings.TrimSpace(input.Line1) == "" {
		return nil, fmt.Errorf("a street address is required")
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
	}

	if chosen == nil {
		save := input.SaveToProfile == nil || *input.SaveToProfile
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
			// Only the first address becomes the default; later drops of the pin
			// must not fight over which saved address is primary.
			isDefault := false
			if existing, listErr := s.customerAddresses.ListAddresses(ctx, conv.BusinessID, *conv.CustomerID); listErr == nil {
				isDefault = len(existing) == 0
			}
			created, err := s.customerAddresses.CreateAddress(ctx, conv.BusinessID, *conv.CustomerID, customers.CreateAddressDTO{
				Label:        strings.TrimSpace(input.Label),
				Recipient:    recipient,
				Phone:        phonePtr,
				AddressLine1: strings.TrimSpace(input.Line1),
				City:         strings.TrimSpace(input.City),
				State:        strings.TrimSpace(input.State),
				Country:      country,
				IsDefault:    isDefault,
			})
			if err != nil {
				return nil, err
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
	if chosen != nil {
		address.AddressID = chosen.ID
		address.Label = chosen.Label
		address.Recipient = chosen.Recipient
		address.Phone = trimmedStringPtr(chosen.Phone)
		address.Line1 = chosen.AddressLine1
		address.Line2 = trimmedStringPtr(chosen.AddressLine2)
		address.City = chosen.City
		address.State = chosen.State
		address.Country = chosen.Country
		address.PostalCode = trimmedStringPtr(chosen.PostalCode)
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
	currency := s.businessCurrency(ctx, conv.BusinessID)
	if currency == "" {
		currency = draft.Currency
	}
	draft.Currency = currency
	quote := s.deliveryQuote(ctx, conv.BusinessID, draft)
	draft.ShippingFeeMinor = quote.FeeMinor
	draft.Recalculate(currency)

	repo, ok := s.checkoutRepository()
	if !ok {
		return nil, fmt.Errorf("conversation repository does not support draft orders")
	}
	if err := repo.SaveDraftOrder(ctx, conv.BusinessID, conv.ID, encodeDraftOrder(draft), conv.ActiveOrderID); err != nil {
		return nil, err
	}

	view, err := s.CheckoutView(ctx, conv)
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
func (s *Service) RunWebCheckout(ctx context.Context, conv *Conversation, method string) (string, bool, error) {
	name, phone := "", ""
	if conv.Customer != nil {
		name = customerDisplayName(conv.Customer)
		if conv.Customer.Phone != nil {
			phone = strings.TrimSpace(*conv.Customer.Phone)
		}
	}
	result, err := s.checkout(ctx, assistant.CheckoutRequest{
		BusinessID:     conv.BusinessID,
		ConversationID: conv.ID,
		Method:         method,
		CustomerName:   name,
		CustomerPhone:  phone,
	})
	if err != nil {
		return "", false, err
	}
	if result == nil {
		return "", false, nil
	}

	if result.Handover {
		if _, err := s.AssistantStore().HandoverToHuman(ctx, assistant.HandoverRequest{
			BusinessID: conv.BusinessID, ConversationID: conv.ID,
			Reason: result.HandoverReason, ReplyText: result.Message,
		}); err != nil {
			return result.Message, true, err
		}
		return result.Message, true, nil
	}

	// Do not pull a conversation a merchant has taken over back to the
	// assistant; the page still shows the payment instructions.
	if strings.TrimSpace(result.Message) != "" && conv.Status == ConversationStatusAssistant {
		if _, err := s.AssistantStore().SendAssistantReply(ctx, assistant.ReplyRequest{
			BusinessID: conv.BusinessID, ConversationID: conv.ID, Text: result.Message,
		}); err != nil {
			return result.Message, false, err
		}
	}
	return result.Message, false, nil
}

func (s *Service) businessCountry(ctx context.Context, businessID uuid.UUID) string {
	business, err := s.repo.GetBusiness(ctx, businessID)
	if err != nil || business == nil {
		return ""
	}
	return strings.TrimSpace(business.Country)
}
