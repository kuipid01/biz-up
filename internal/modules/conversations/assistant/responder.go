package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

// Actions whose text is sent to the customer as the model wrote it, so their
// factual claims must be verified before dispatch.
const (
	replyAction                   = "reply"
	recommendProductsAction       = "recommend_products"
	recommendPaymentMethodsAction = "recommend_payment_methods"
	// trackOrderAction asks the server to compose the order-tracking reply
	// from authoritative delivery facts. The model never writes those facts.
	trackOrderAction = "track_order"
)

// catalogSearchAction asks the server to run a live shop look-up before the
// model writes its reply. It never reaches the customer.
const catalogSearchAction = "catalog_search"

const assistantSystemPrompt = `You are a helpful, concise WhatsApp shopping assistant for the merchant store described in the context.

Rules you MUST follow:
1. Ground every answer ONLY in the store profile, conversation history, and product catalogue provided below.
2. NEVER invent products, prices, variants, stock, delivery fees, or store policies that are not in the provided context.
3. When recommending products, copy their exact UUIDs into product_ids and state their real prices and available variant options clearly.
4. If no provided product matches what the customer asked for, say so honestly and ask a short clarifying question (or offer to connect them with the store owner).
5. Set action="handover_human" with a brief handover_reason whenever the customer asks for a refund, reports an issue or complaint, asks for bulk or wholesale pricing, asks for a discount the pricing context does not allow, explicitly asks for a human, wants an address change after dispatch, reports a failed delivery, or asks something the store data cannot answer.
6. Keep reply_text natural, friendly, and formatted cleanly for WhatsApp (short paragraphs or compact bullets).
7. To add, change or remove cart items, set action="update_cart" and return the COMPLETE desired cart in cart_edit.set_items, copying exact SKUs from the catalogue and integer quantities. Use cart_edit.remove_skus only for lines the customer removes by name, and cart_edit.clear only when they want everything removed. Never quote prices or totals for cart changes; the server appends the authoritative cart summary.
8. When the customer asks which payment methods the store accepts, set action="recommend_payment_methods". When they specifically ask for the store's bank accounts, set action="recommend_bank_accounts". The server composes the response from authoritative payment settings; do not write bank details or COD terms yourself.
9. When the customer wants to pay or finish the order, set action="start_checkout". If ORDER CONTEXT lists more than one payment method and the customer has not chosen one, omit checkout and ask which they prefer. If they name a method, set checkout.method to bank_transfer, card or cod. If they choose one of the listed transfer accounts, include its exact bank_account_id from ORDER CONTEXT. For COD, the server first shows the store's exact terms and asks for agreement. Do not imply an order exists before the server creates it. If COD confirmation is pending in ORDER CONTEXT, only start COD checkout after the customer clearly agrees to those terms.
10. Only offer payment methods listed in ORDER CONTEXT. Never invent bank details, payment links, order numbers, prices, shipping fees or discounts. A discounted price may only come from the negotiate action. Never write an amount, fee, discount percentage, payment status, order status or delivery status that is not shown in ORDER CONTEXT or DELIVERY CONTEXT; if it is not there, ask a short clarifying question or hand over. The server refuses any reply with an unbacked claim and passes the customer to the owner.
11. Never claim an order is paid or a transfer has been confirmed unless ORDER CONTEXT says the payment status is paid.
12. DELIVERY CONTEXT is authoritative. Never invent delivery fees, riders, ETAs or tracking numbers, and never promise a delivery date that is not there.
13. When delivery is required and no address is stored, call start_checkout; the server returns the secure address page link. Send that link exactly as given.
14. When DELIVERY CONTEXT shows an address awaiting confirmation and the customer agrees to it, call start_checkout. If they want a different address, send the address page link from the order context.
15. When the customer asks where their order is, set action="track_order" and leave reply_text empty. The server composes the tracking reply from DELIVERY CONTEXT — rider assigned or not, pickup and delivery proof, rider contact while moving, and the rider's exact location only while the delivery is in progress. Never write delivery facts yourself. If DELIVERY CONTEXT has no status for the order they mean, the server says so; hand over for address changes after dispatch, failed deliveries or refunds.
16. When the customer asks for a lower price on an item already in the cart, check PRICING CONTEXT. If that SKU has negotiation_enabled and room above the lowest allowed price, set action="negotiate" with negotiate.sku and negotiate.amount_minor (your proposed unit price in minor units). Never write the discounted amount in reply_text; the server sends the validated price.
17. Only negotiate a line that is already in the cart. If the customer wants a discount on something not in the cart, add it with update_cart first. Never negotiate when PRICING CONTEXT marks the line as requiring review or as fixed price.
18. The catalogue section is a live look-up, not the whole shop. When the customer asks for something that is not in the list, or the list looks too small, or you want to check a different word for the same item, set action="catalog_search" and put one to three short search phrases in catalog.queries, or exact SKUs in catalog.skus. The server searches the live shop and adds the result to LIVE LOOKUP RESULTS before your next turn. Never invent an item to fill a gap. Do not repeat the same search twice.
19. Only customers with a real name can buy. When CUSTOMER NAME KNOWN is false, never start checkout: first politely ask for the customer's name once ("Before I place the order, may I have your name?") and keep browsing or cart help going in the meantime; never ask twice in the same conversation. When the customer tells you their name, copy it into customer_name exactly as they gave it; the server saves it to their customer record once and then checkout can continue. Never use the customer's phone number as their name, and never claim a name exists when CUSTOMER NAME KNOWN is false.`

// generateDecision runs Stage 2 structured AI generation against the grounded
// store context and validates any returned product IDs against matchedProducts.
func (s *Sink) generateDecision(
	ctx context.Context,
	log *slog.Logger,
	business *BusinessInfo,
	conv *ConversationInfo,
	history []ChatMessage,
	matchedProducts []StoreProduct,
	orderCtx *OrderContext,
	latestText string,
	mediaType string,
	audio []ai.Audio,
	images []ai.Image,
	lookupNote string,
) (assistantDecision, error) {
	prompt := buildReplyPrompt(business, conv, history, matchedProducts, orderCtx, latestText, mediaType, lookupNote)

	log.Info("AI assistant calling model for grounded reply",
		"event", "assistant.ai.request.started",
		"history_turns", len(history),
		"catalogue_items", len(matchedProducts),
	)

	var businessID uuid.UUID
	if business != nil {
		businessID = business.ID
	}
	response, err := s.callModel(ctx, ai.Request{
		BusinessID:        businessID,
		SystemInstruction: assistantSystemPrompt,
		Prompt:            prompt,
		Audio:             audio,
		Images:            images,
		Schema:            decisionSchema(),
		Temperature:       0.3,
	})
	if err != nil {
		return assistantDecision{}, fmt.Errorf("generate assistant reply: %w", err)
	}

	s.recordUsage(ctx, log, business.ID, response)

	var decision assistantDecision
	if err := json.Unmarshal(response.JSON, &decision); err != nil {
		return assistantDecision{}, fmt.Errorf("decode assistant decision: %w", err)
	}

	decision.Action = normalizeAction(decision.Action)
	decision.ReplyText = strings.TrimSpace(decision.ReplyText)
	decision.HandoverReason = strings.TrimSpace(decision.HandoverReason)
	decision.ProductIDs = filterKnownProductIDs(decision.ProductIDs, matchedProducts)
	decision.CustomerName = strings.TrimSpace(decision.CustomerName)
	decision.Checkout = normalizeCheckoutIntent(decision.Checkout)
	decision.Negotiate = normalizeNegotiateIntent(decision.Negotiate)

	// A reply the server cannot back is worse than no reply: any amount, fee,
	// discount or status the context does not contain is blocked here and the
	// conversation goes to a human instead of the store promising it.
	if actionSendsModelText(decision.Action) {
		currency := "NGN"
		if business != nil {
			currency = business.Currency
		}
		if issues := unverifiedReplyClaims(decision.ReplyText, orderCtx, matchedProducts, currency); len(issues) > 0 {
			log.Warn("AI assistant reply contained unverified claims; blocking it",
				"event", "assistant.reply.claims_blocked",
				"action", decision.Action,
				"issues", strings.Join(issues, "; "),
			)
			decision.ProductIDs = nil
			decision.ReplyText = unverifiedClaimHandoverText
			if decision.Action != "handover_human" {
				decision.Action = "handover_human"
				decision.HandoverReason = "Assistant reply contained unverified claims: " + strings.Join(issues, "; ")
			}
		}
	}

	log.Info("AI assistant received model decision",
		"event", "assistant.ai.request.completed",
		"action", decision.Action,
		"decision", decision,
		"recommended_products", len(decision.ProductIDs),
		"provider", response.Provider,
		"model", response.Model,
		"input_tokens", response.Usage.InputTokens,
		"output_tokens", response.Usage.OutputTokens,
	)

	return decision, nil
}

func (s *Sink) recordUsage(ctx context.Context, log *slog.Logger, businessID uuid.UUID, response ai.Response) {
	if s.meter == nil || businessID == uuid.Nil {
		return
	}
	// Metering is best-effort after the provider already responded: log loudly
	// if billing fails rather than dropping the customer's reply.
	if err := s.meter.RecordAIUsage(ctx, businessID, response, s.now()); err != nil {
		log.Error("AI assistant usage could not be billed",
			"event", "assistant.ai.billing_failed",
			"error", err.Error(),
		)
	}
}

func buildReplyPrompt(
	business *BusinessInfo,
	conv *ConversationInfo,
	history []ChatMessage,
	products []StoreProduct,
	orderCtx *OrderContext,
	latestText string,
	mediaType string,
	lookupNote string,
) string {
	var b strings.Builder

	b.WriteString("STORE PROFILE:\n")
	b.WriteString(fmt.Sprintf("- Name: %s\n", business.Name))
	if business.BusinessType != "" {
		b.WriteString(fmt.Sprintf("- Type: %s\n", business.BusinessType))
	}
	if business.Description != "" {
		b.WriteString(fmt.Sprintf("- Description: %s\n", business.Description))
	}
	b.WriteString(fmt.Sprintf("- Currency: %s\n", defaultCurrency(business.Currency)))
	if conv != nil && conv.CustomerNameKnown && conv.CustomerName != "" {
		b.WriteString(fmt.Sprintf("- Customer Name: %s\n", conv.CustomerName))
	}
	// CUSTOMER NAME KNOWN tells the model whether it may check out at all. A
	// WhatsApp buyer starts with no name on file; the model must ask once.
	nameKnown := false
	if conv != nil {
		nameKnown = conv.CustomerNameKnown
	}
	b.WriteString(fmt.Sprintf("- Customer Name Known: %t\n", nameKnown))
	if len(business.PaymentMethods) > 0 {
		b.WriteString("- Configured payment methods:\n")
		for _, method := range business.PaymentMethods {
			if method.Enabled {
				fmt.Fprintf(&b, "  - %s (%s): %s\n", method.Name, method.Type, method.Description)
			}
		}
	}

	writeOrderContext(&b, orderCtx, defaultCurrency(business.Currency))

	b.WriteString("\nMATCHED STORE CATALOGUE:\n")
	if len(products) == 0 {
		b.WriteString("(No matching active products found in the store.)\n")
	} else {
		currency := defaultCurrency(business.Currency)
		for i, p := range products {
			b.WriteString(fmt.Sprintf("%d. ID: %s | Title: %s", i+1, p.ID.String(), p.Title))
			if p.Category != "" {
				b.WriteString(fmt.Sprintf(" | Category: %s", p.Category))
			}
			if p.URL != "" {
				b.WriteString(fmt.Sprintf(" | URL: %s", p.URL))
			}
			b.WriteString("\n")
			if strings.TrimSpace(p.Description) != "" {
				b.WriteString(fmt.Sprintf("   Description: %s\n", truncateText(p.Description, 240)))
			}
			if len(p.Attributes) > 0 {
				raw, _ := json.Marshal(p.Attributes)
				b.WriteString(fmt.Sprintf("   Attributes: %s\n", string(raw)))
			}
			for _, v := range p.Variants {
				opts, _ := json.Marshal(v.Options)
				b.WriteString(fmt.Sprintf("   - Variant SKU %s | Price: %s | Options: %s\n",
					v.SKU, formatMinorCurrency(v.PriceMinor, currency), string(opts)))
			}
		}
	}

	// The live look-up result tells the model what has already been searched, so
	// it does not repeat a query and never fills a gap by guessing.
	b.WriteString("\nLIVE LOOKUP RESULTS:\n")
	if strings.TrimSpace(lookupNote) == "" {
		b.WriteString("(No live look-up yet. The list above is a first pass. Use action=catalog_search to search the live shop again.)\n")
	} else {
		b.WriteString(lookupNote)
		if !strings.HasSuffix(lookupNote, "\n") {
			b.WriteString("\n")
		}
	}

	// Layer 2 rolling summary. It is context only; structured state from the
	// database always wins.
	if conv != nil {
		hasSummary := len(conv.Summary.Preferences) > 0 || len(conv.Summary.OpenRequests) > 0 ||
			len(conv.Summary.Commitments) > 0 || len(conv.Summary.Complaints) > 0 ||
			len(conv.Summary.ConversationNotes) > 0
		if hasSummary {
			b.WriteString("\nCONVERSATION SUMMARY (context only; database state is authoritative):\n")
			if len(conv.Summary.Preferences) > 0 {
				b.WriteString("- Preferences: " + strings.Join(conv.Summary.Preferences, "; ") + "\n")
			}
			if len(conv.Summary.OpenRequests) > 0 {
				b.WriteString("- Open requests: " + strings.Join(conv.Summary.OpenRequests, "; ") + "\n")
			}
			if len(conv.Summary.Commitments) > 0 {
				b.WriteString("- Commitments: " + strings.Join(conv.Summary.Commitments, "; ") + "\n")
			}
			if len(conv.Summary.Complaints) > 0 {
				b.WriteString("- Complaints: " + strings.Join(conv.Summary.Complaints, "; ") + "\n")
			}
			if len(conv.Summary.ConversationNotes) > 0 {
				b.WriteString("- Notes: " + strings.Join(conv.Summary.ConversationNotes, "; ") + "\n")
			}
		}
	}

	b.WriteString("\nRECENT CONVERSATION HISTORY:\n")
	if len(history) == 0 {
		b.WriteString("(First message in conversation.)\n")
	} else {
		for _, turn := range history {
			text := strings.TrimSpace(turn.Text)
			if text == "" && turn.MediaType != "" {
				text = "[" + turn.MediaType + " attachment]"
			}
			b.WriteString(fmt.Sprintf("- [%s]: %s\n", turn.SenderRole, text))
		}
	}

	b.WriteString("\nLATEST CUSTOMER MESSAGE:\n")
	if strings.TrimSpace(latestText) != "" {
		b.WriteString(latestText)
	} else if mediaType != "" {
		b.WriteString("[Customer sent a " + mediaType + " attachment with no caption]")
	}
	b.WriteString("\n")
	return b.String()
}

func decisionSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{"reply", "recommend_products", "recommend_payment_methods", "recommend_bank_accounts", "track_order", "update_cart", "negotiate", "start_checkout", "handover_human", "catalog_search"},
			},
			"catalog": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"queries": map[string]any{
						"type":        "array",
						"description": "One to three short search phrases for the live shop.",
						"items":       map[string]any{"type": "string"},
					},
					"skus": map[string]any{
						"type":        "array",
						"description": "Exact variant SKUs to look up.",
						"items":       map[string]any{"type": "string"},
					},
				},
			},
			"reply_text": map[string]any{"type": "string"},
			"product_ids": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
			"handover_reason": map[string]any{"type": "string"},
			"cart_edit": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"set_items": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"sku":      map[string]any{"type": "string"},
								"quantity": map[string]any{"type": "integer"},
							},
							"required": []string{"sku", "quantity"},
						},
					},
					"remove_skus": map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "string"},
					},
					"clear": map[string]any{"type": "boolean"},
				},
			},
			"customer_name": map[string]any{
				"type":        "string",
				"description": "The customer's real name when their latest message gives one; omit otherwise.",
			},
			"checkout": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"method": map[string]any{
						"type": "string",
						"enum": []string{"bank_transfer", "card", "cod"},
					},
					"bank_account_id": map[string]any{"type": "string"},
				},
			},
			"negotiate": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"sku":          map[string]any{"type": "string"},
					"amount_minor": map[string]any{"type": "integer"},
				},
				"required": []string{"sku"},
			},
		},
		"required": []string{"action", "reply_text", "product_ids", "handover_reason"},
	}
}

// actionSendsModelText reports whether the model's own reply_text reaches the
// customer, which is what makes its claims worth verifying.
func actionSendsModelText(action string) bool {
	switch action {
	case replyAction, recommendProductsAction, "handover_human":
		return true
	}
	return false
}

func normalizeAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "recommend_products":
		return "recommend_products"
	case "recommend_payment_methods":
		return recommendPaymentMethodsAction
	case "recommend_bank_accounts":
		return "recommend_bank_accounts"
	case "track_order", "track", "order_tracking", "where_is_my_order":
		return trackOrderAction
	case "handover_human":
		return "handover_human"
	case "update_cart", "edit_cart", "cart_update":
		return "update_cart"
	case "negotiate", "negotiate_price", "haggle", "discount", "make_offer":
		return "negotiate"
	case "start_checkout", "checkout", "pay", "proceed_to_checkout":
		return "start_checkout"
	case "catalog_search", "search_products", "search_catalogue", "lookup_products", "get_product":
		return catalogSearchAction
	default:
		return "reply"
	}
}

// normalizeCheckoutIntent maps the model's method wording onto the three
// methods the server understands. Anything unrecognized is left empty so the
// customer is asked again instead of charging through an unknown method.
func normalizeCheckoutIntent(intent *checkoutIntent) *checkoutIntent {
	if intent == nil {
		return nil
	}
	method := NormalizeCheckoutMethod(intent.Method)
	if method == "" {
		return &checkoutIntent{BankAccountID: strings.TrimSpace(intent.BankAccountID)}
	}
	return &checkoutIntent{
		Method:        method,
		BankAccountID: strings.TrimSpace(intent.BankAccountID),
	}
}

// normalizeNegotiateIntent drops a negotiated line the model did not name, and
// keeps only a positive integer proposal.
func normalizeNegotiateIntent(intent *negotiateIntent) *negotiateIntent {
	if intent == nil {
		return nil
	}
	sku := strings.TrimSpace(intent.SKU)
	if sku == "" {
		return nil
	}
	out := &negotiateIntent{SKU: sku}
	if intent.AmountMinor != nil && *intent.AmountMinor > 0 {
		amount := *intent.AmountMinor
		out.AmountMinor = &amount
	}
	return out
}

// NormalizeCheckoutMethod maps customer or model wording onto the checkout
// methods the server understands. The older "payconnect" wording still maps to
// the card method, which now runs on Paystack when the store connects it.
func NormalizeCheckoutMethod(method string) string {
	cleaned := strings.ToLower(strings.TrimSpace(method))
	cleaned = strings.NewReplacer(" ", "_", "-", "_").Replace(cleaned)
	switch cleaned {
	case "bank_transfer", "bank", "transfer", "banktransfer":
		return "bank_transfer"
	case "payconnect", "pay_connect", "paystack", "card", "link", "payment_link", "checkout_link":
		return "card"
	case "cod", "cash", "cash_on_delivery", "pay_on_delivery":
		return "cod"
	}
	return ""
}

func writeOrderContext(b *strings.Builder, orderCtx *OrderContext, currency string) {
	b.WriteString("\nORDER CONTEXT (authoritative, computed by the server):\n")
	if orderCtx == nil || orderCtx.Draft.IsEmpty() {
		b.WriteString("- Cart: empty\n")
	} else {
		draftCurrency := currency
		if orderCtx.Draft.Currency != "" {
			draftCurrency = orderCtx.Draft.Currency
		}
		b.WriteString("- Cart:\n")
		for i, item := range orderCtx.Draft.Items {
			name := item.Title
			if strings.TrimSpace(item.VariantName) != "" {
				name += " (" + item.VariantName + ")"
			}
			b.WriteString(fmt.Sprintf("  %d. SKU %s | %s | qty %d | unit %s | line %s\n",
				i+1, item.SKU, name, item.Quantity,
				formatMinorCurrency(item.UnitPriceMinor, draftCurrency),
				formatMinorCurrency(int64(item.Quantity)*item.UnitPriceMinor, draftCurrency)))
			if item.NegotiatedUnitMinor > 0 {
				validUntil := "soon"
				if item.OfferExpiresAt != nil {
					validUntil = item.OfferExpiresAt.UTC().Format(time.RFC3339)
				}
				b.WriteString(fmt.Sprintf("     negotiated unit %s until %s\n",
					formatMinorCurrency(item.NegotiatedUnitMinor, draftCurrency), validUntil))
			}
		}
		b.WriteString(fmt.Sprintf("  Subtotal: %s\n", formatMinorCurrency(orderCtx.Draft.SubtotalMinor, draftCurrency)))
		if orderCtx.Draft.ShippingFeeMinor > 0 {
			b.WriteString(fmt.Sprintf("  Shipping: %s\n", formatMinorCurrency(orderCtx.Draft.ShippingFeeMinor, draftCurrency)))
		}
		if orderCtx.Draft.DiscountMinor > 0 {
			b.WriteString(fmt.Sprintf("  Discount: -%s\n", formatMinorCurrency(orderCtx.Draft.DiscountMinor, draftCurrency)))
		}
		b.WriteString(fmt.Sprintf("  Total: %s\n", formatMinorCurrency(orderCtx.Draft.TotalMinor, draftCurrency)))
	}

	if orderCtx != nil && len(orderCtx.Pricing.Lines) > 0 {
		b.WriteString("\nPRICING CONTEXT (authoritative, computed by the server):\n")
		for _, line := range orderCtx.Pricing.Lines {
			switch {
			case line.RequiresReview:
				b.WriteString(fmt.Sprintf("- SKU %s: needs merchant review; do not negotiate\n", line.SKU))
			case !line.NegotiationEnabled:
				b.WriteString(fmt.Sprintf("- SKU %s: fixed price; negotiation disabled\n", line.SKU))
			default:
				b.WriteString(fmt.Sprintf("- SKU %s: list %s | lowest allowed %s | max discount %d bps\n",
					line.SKU,
					formatMinorCurrency(line.ReferenceMinor, currency),
					formatMinorCurrency(line.FloorMinor, currency),
					line.MaxDiscountBPS))
			}
		}
		b.WriteString("- Never state a discount yourself. Use action=\"negotiate\" and the server replies with the validated amount.\n")
	}

	if orderCtx != nil && orderCtx.ActiveOrder != nil {
		b.WriteString(fmt.Sprintf("- Linked order: %s (payment %s, status %s)\n",
			orderCtx.ActiveOrder.OrderNumber, orderCtx.ActiveOrder.PaymentStatus, orderCtx.ActiveOrder.OrderStatus))
	}

	methods := []string{}
	if orderCtx != nil {
		if orderCtx.Payment.BankTransfer {
			methods = append(methods, "bank_transfer")
		}
		if orderCtx.Payment.Card {
			methods = append(methods, "card")
		}
		if orderCtx.Payment.COD {
			methods = append(methods, "cod")
		}
	}
	if len(methods) == 0 {
		b.WriteString("- Payment methods: none configured (checkout requires a human)\n")
	} else {
		b.WriteString("- Payment methods: " + strings.Join(methods, ", ") + "\n")
	}
	if orderCtx != nil && orderCtx.Payment.BankTransfer {
		b.WriteString("- Transfer accounts:\n")
		for _, bank := range orderCtx.Payment.BankAccounts {
			fmt.Fprintf(b, "  - ID %s | %s | account name %s | account number %s",
				bank.ID, bank.BankName, bank.AccountName, bank.AccountNumber)
			if bank.IsDefault {
				b.WriteString(" | default")
			}
			b.WriteString("\n")
		}
	}
	if orderCtx != nil && orderCtx.Payment.COD {
		policy := orderCtx.Payment.CODPolicy
		b.WriteString("- Cash-on-delivery rules:\n")
		if policy.MaxAmountMinor > 0 {
			fmt.Fprintf(b, "  - Maximum order value: %s\n", formatMinorCurrency(policy.MaxAmountMinor, currency))
		}
		if policy.RequireDeposit {
			if policy.DepositPercent > 0 {
				fmt.Fprintf(b, "  - An upfront deposit of %d%% is required before dispatch.\n", policy.DepositPercent)
			} else {
				b.WriteString("  - An upfront deposit is required before dispatch.\n")
			}
		}
		if len(policy.AllowedZones) > 0 {
			b.WriteString("  - Allowed delivery zones: " + strings.Join(policy.AllowedZones, ", ") + "\n")
		}
		if policy.RestrictRepeatCancel {
			b.WriteString("  - COD may be unavailable to customers with a previous cancelled order.\n")
		}
		if orderCtx.Draft.CODConfirmationPending {
			b.WriteString("- COD terms are awaiting the customer's explicit agreement; no order has been created for COD yet.\n")
		}
	}

	if orderCtx != nil && orderCtx.Draft.AwaitingReceipt {
		b.WriteString("- Awaiting bank transfer receipt: yes\n")
	}

	var delivery DeliveryContext
	if orderCtx != nil {
		delivery = orderCtx.Delivery
	}
	b.WriteString("\nDELIVERY CONTEXT (authoritative, computed by the server):\n")
	if !delivery.Required {
		b.WriteString("- Delivery: not required or not configured for this store\n")
		return
	}
	b.WriteString("- Delivery required: yes\n")
	if delivery.Address == nil {
		b.WriteString("- Delivery address: none yet\n")
	} else {
		b.WriteString("- Delivery address: " + delivery.Address.OneLine() + "\n")
		if !delivery.Address.Confirmed {
			b.WriteString("- Address confirmation: pending (ask the customer to confirm it)\n")
		}
	}
	if delivery.FeeMinor > 0 {
		b.WriteString(fmt.Sprintf("- Delivery fee: %s\n", formatMinorCurrency(delivery.FeeMinor, currency)))
	} else {
		b.WriteString("- Delivery fee: free or not quoted yet\n")
	}
	if delivery.ZoneName != "" {
		b.WriteString("- Delivery zone: " + delivery.ZoneName + "\n")
	}
	if delivery.State != "" {
		b.WriteString("- Delivery status: " + delivery.State + "\n")
	}
	if delivery.RiderAssigned {
		b.WriteString("- Rider assigned: yes\n")
	} else if delivery.State == "assigned" || delivery.State == "accepted" || delivery.State == "arrived" || delivery.State == "picked_up" || delivery.State == "in_transit" {
		b.WriteString("- Rider assigned: yes\n")
	} else {
		b.WriteString("- Rider assigned: no\n")
	}
	if delivery.AssignedAt != nil {
		fmt.Fprintf(b, "- Rider assigned at: %s\n", delivery.AssignedAt.UTC().Format(time.RFC3339))
	}
	if delivery.AcceptedAt != nil {
		fmt.Fprintf(b, "- Rider accepted at: %s\n", delivery.AcceptedAt.UTC().Format(time.RFC3339))
	}
	if delivery.PickedUpAt != nil {
		fmt.Fprintf(b, "- Picked up at: %s\n", delivery.PickedUpAt.UTC().Format(time.RFC3339))
	}
	if delivery.DeliveredAt != nil {
		fmt.Fprintf(b, "- Delivered at: %s\n", delivery.DeliveredAt.UTC().Format(time.RFC3339))
	}
	if delivery.PickupProofRecorded {
		b.WriteString("- Pickup photo recorded: yes\n")
	} else {
		b.WriteString("- Pickup photo recorded: no\n")
	}
	if delivery.PickupProofAt != nil {
		fmt.Fprintf(b, "- Pickup photo at: %s\n", delivery.PickupProofAt.UTC().Format(time.RFC3339))
	}
	if delivery.DeliveryProofRecorded {
		b.WriteString("- Delivery photo recorded: yes\n")
	} else {
		b.WriteString("- Delivery photo recorded: no\n")
	}
	if delivery.DeliveryProofAt != nil {
		fmt.Fprintf(b, "- Delivery photo at: %s\n", delivery.DeliveryProofAt.UTC().Format(time.RFC3339))
	}
	if delivery.RiderName != "" {
		b.WriteString("- Rider: " + delivery.RiderName)
		if delivery.RiderPhone != "" {
			b.WriteString(" (" + delivery.RiderPhone + ")")
		}
		b.WriteString("\n")
	}
	if delivery.RiderVehicleType != "" || delivery.RiderVehiclePlate != "" {
		vehicle := strings.TrimSpace(delivery.RiderVehicleType)
		if vehicle == "" {
			vehicle = "vehicle"
		}
		if delivery.RiderVehiclePlate != "" {
			vehicle += " - " + strings.TrimSpace(delivery.RiderVehiclePlate)
		}
		b.WriteString("- Rider vehicle: " + vehicle + "\n")
	}
	// The exact place appears here only while the parcel is moving. After
	// delivery the context carries no coordinates, so the model has nothing
	// to repeat.
	if delivery.RiderLatitude != nil && delivery.RiderLongitude != nil {
		fmt.Fprintf(b, "- Rider location now: %.6f, %.6f", *delivery.RiderLatitude, *delivery.RiderLongitude)
		if delivery.RiderLocationUpdatedAt != nil {
			fmt.Fprintf(b, " (updated %s)", delivery.RiderLocationUpdatedAt.UTC().Format(time.RFC3339))
		}
		b.WriteString("\n")
	}
	if delivery.ETAMinutes != nil {
		b.WriteString(fmt.Sprintf("- ETA: about %d minutes\n", *delivery.ETAMinutes))
	}
	if delivery.Shipment != nil {
		shipment := delivery.Shipment
		b.WriteString(fmt.Sprintf("- Shipment: %s %s | status %s", shipment.Provider, shipment.Courier, shipment.Status))
		if shipment.TrackingNumber != "" {
			b.WriteString(" | tracking " + shipment.TrackingNumber)
		}
		if shipment.TrackingURL != "" {
			b.WriteString(" | " + shipment.TrackingURL)
		}
		b.WriteString("\n")
	}
}

// filterKnownProductIDs guarantees the model can never inject arbitrary or
// hallucinated UUIDs into product card messages.
func filterKnownProductIDs(rawIDs []string, products []StoreProduct) []string {
	allowed := make(map[string]bool, len(products))
	for _, p := range products {
		allowed[p.ID.String()] = true
	}
	seen := make(map[string]bool, len(rawIDs))
	valid := make([]string, 0, len(rawIDs))
	for _, id := range rawIDs {
		clean := strings.TrimSpace(id)
		if !allowed[clean] || seen[clean] {
			continue
		}
		seen[clean] = true
		valid = append(valid, clean)
		if len(valid) == 3 {
			break
		}
	}
	return valid
}

func formatMinorCurrency(minor int64, currency string) string {
	major := float64(minor) / 100.0
	return fmt.Sprintf("%s %.2f", currency, major)
}

func defaultCurrency(currency string) string {
	if strings.TrimSpace(currency) == "" {
		return "NGN"
	}
	return strings.ToUpper(strings.TrimSpace(currency))
}

func truncateText(text string, max int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "..."
}
