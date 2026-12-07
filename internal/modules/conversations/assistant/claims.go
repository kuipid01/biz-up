package assistant

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// unverifiedClaimHandoverText replaces a model reply that asserted something
// the server cannot confirm. The customer still gets an answer, and a human
// takes over instead of the store stating an unverified price or status.
const unverifiedClaimHandoverText = "Let me confirm that first — I'm connecting you with the store owner, who will follow up here shortly."

var (
	// Only currency-marked amounts are treated as money. Bare numbers are
	// quantities, sizes and order references, not claims to verify.
	replyAmountPattern = regexp.MustCompile(`(?i)(?:₦|NGN|USD|EUR|GBP|KES|KSh|GHS|₵|\$|€|£)\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)|([0-9][0-9,]*(?:\.[0-9]{1,2})?)\s*(?:naira|ngn|usd|dollars?|euros?)`)

	replyDiscountPctPattern = regexp.MustCompile(`(?i)([0-9]{1,3})\s*%\s*(?:off|discount)`)

	replyPaymentClaimPattern = regexp.MustCompile(`(?i)\b(?:payment|transfer)\s+(?:has been|was|is|been)\s+(?:received|confirmed|successful|complete[d]?)\b|\bpayment confirmed\b|\byou(?:'ve| have)\s+already\s+paid\b`)

	replyOrderPaidPattern = regexp.MustCompile(`(?i)\b(?:order|it)\s+(?:has been|was|is|'s)\s+(?:already\s+)?paid\b`)

	replyOrderConfirmedPattern = regexp.MustCompile(`(?i)\b(?:order|it)\s+(?:has been|was|is|'s)\s+(?:already\s+)?confirmed\b`)

	replyDeliveryClaimPattern = regexp.MustCompile(`(?i)\b(shipped|dispatched|out for delivery|delivered)\b`)

	replyFreeDeliveryPattern = regexp.MustCompile(`(?i)\b(?:free|no charge for|waived)\s+(?:delivery|shipping)\b|\b(?:delivery|shipping)\s+is\s+(?:completely\s+)?free\b`)
)

// unverifiedReplyClaims lists factual claims in a model reply that the server
// cannot back with its authoritative context. An empty result means the reply
// is safe to send; anything else must be replaced and handed to a human.
//
// The model is allowed to quote prices and totals exactly as they appear in the
// catalogue, cart or linked order. Everything else — invented amounts, discount
// percentages with no validated offer, payment/shipment states the order does
// not have — is a claim the store would have to honour and cannot.
func unverifiedReplyClaims(
	text string,
	orderCtx *OrderContext,
	products []StoreProduct,
	currency string,
) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	currency = defaultCurrency(currency)

	draft := DraftOrder{}
	deliveryState := ""
	paid := false
	hasOrder := false
	if orderCtx != nil {
		draft = orderCtx.Draft
		deliveryState = strings.ToLower(strings.TrimSpace(orderCtx.Delivery.State))
		if orderCtx.ActiveOrder != nil {
			hasOrder = true
			paid = strings.EqualFold(orderCtx.ActiveOrder.PaymentStatus, "paid")
		}
	}

	allowed := map[int64]bool{0: true}
	for _, product := range products {
		for _, variant := range product.Variants {
			allowed[variant.PriceMinor] = true
		}
	}
	for _, item := range draft.Items {
		allowed[item.UnitPriceMinor] = true
		if item.NegotiatedUnitMinor > 0 {
			allowed[item.NegotiatedUnitMinor] = true
		}
	}
	if orderCtx != nil {
		for _, amount := range []int64{
			draft.SubtotalMinor,
			draft.TotalMinor,
			draft.DiscountMinor,
			draft.ShippingFeeMinor,
			orderCtx.Delivery.FeeMinor,
		} {
			allowed[amount] = true
		}
		if orderCtx.ActiveOrder != nil {
			allowed[orderCtx.ActiveOrder.TotalMinor] = true
		}
	}

	var issues []string
	seen := make(map[string]bool, 4)
	add := func(issue string) {
		if seen[issue] {
			return
		}
		seen[issue] = true
		issues = append(issues, issue)
	}

	for _, match := range replyAmountPattern.FindAllStringSubmatch(text, -1) {
		raw := match[1]
		if raw == "" {
			raw = match[2]
		}
		value, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", ""), 64)
		if err != nil {
			continue
		}
		minor := int64(math.Round(value * 100))
		if !allowed[minor] {
			add("amount " + formatMinorCurrency(minor, currency) + " is not in the store or order context")
		}
	}

	computedPct := 0
	if draft.SubtotalMinor > 0 && draft.DiscountMinor > 0 {
		computedPct = int(draft.DiscountMinor * 100 / draft.SubtotalMinor)
	}
	for _, match := range replyDiscountPctPattern.FindAllStringSubmatch(text, -1) {
		pct, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		if computedPct == 0 || absInt(pct-computedPct) > 1 {
			add(fmt.Sprintf("discount of %d%% is not backed by a validated offer", pct))
		}
	}

	if !paid {
		if idx := replyPaymentClaimPattern.FindStringIndex(text); idx != nil && !negatedClaim(text, idx[0], idx[1]) {
			add("payment is described as received or confirmed but the order is not paid")
		}
		if idx := replyOrderPaidPattern.FindStringIndex(text); idx != nil &&
			!negatedClaim(text, idx[0], idx[1]) && !codPaymentPhrase(text, idx[1]) {
			add("order is described as paid but the order is not paid")
		}
	}
	if !hasOrder {
		if idx := replyOrderConfirmedPattern.FindStringIndex(text); idx != nil && !negatedClaim(text, idx[0], idx[1]) {
			add("order is described as confirmed but no order is linked")
		}
	}

	shippingFee := draft.ShippingFeeMinor
	if orderCtx != nil && orderCtx.Delivery.FeeMinor > shippingFee {
		shippingFee = orderCtx.Delivery.FeeMinor
	}
	if shippingFee > 0 {
		if idx := replyFreeDeliveryPattern.FindStringIndex(text); idx != nil && !negatedClaim(text, idx[0], idx[1]) {
			add("delivery is described as free but a delivery fee is quoted")
		}
	}

	for _, match := range replyDeliveryClaimPattern.FindAllStringSubmatchIndex(text, -1) {
		if negatedClaim(text, match[0], match[1]) || !claimIsAsserted(text, match[0]) {
			continue
		}
		switch strings.ToLower(text[match[2]:match[3]]) {
		case "delivered":
			if deliveryState != "delivered" {
				add("order is described as delivered but delivery status is " + deliveryStateLabel(deliveryState))
			}
		case "shipped", "dispatched", "out for delivery":
			if !shippingStateConfirmed(deliveryState) {
				add("order is described as shipped but delivery status is " + deliveryStateLabel(deliveryState))
			}
		}
	}

	return issues
}

// negatedClaim reports whether the claim is negated nearby ("not shipped
// yet", "hasn't been paid"), in which case it is safe. The window covers both
// the sentence leading up to the claim and the claim itself, because negation
// usually sits inside it: "your order is not paid".
func negatedClaim(text string, start, end int) bool {
	from := start - 25
	if from < 0 {
		from = 0
	}
	window := strings.ToLower(text[from:end])
	for _, marker := range []string{"not ", "n't ", "never ", "no ", "yet to ", "without "} {
		if strings.Contains(window, marker) {
			return true
		}
	}
	return false
}

// claimIsAsserted requires an auxiliary verb right before the claim, so
// "we can have it shipped" or "delivery options" is not read as a statement
// that the order has shipped. "has shipped", "was delivered" and "will be
// shipped" are asserted, and the last is still a promise the server cannot
// back without a shipment.
func claimIsAsserted(text string, start int) bool {
	from := start - 20
	if from < 0 {
		from = 0
	}
	fields := strings.Fields(strings.ToLower(text[from:start]))
	if len(fields) == 0 {
		return false
	}
	last := strings.TrimRight(fields[len(fields)-1], ".,!?:;")
	switch last {
	case "has", "have", "had", "was", "were", "is", "are", "been", "be", "already", "just", "gets", "got":
		return true
	}
	return false
}

// codPaymentPhrase allows "paid on delivery", which is accurate for a cash on
// delivery order even though no payment has been received yet.
func codPaymentPhrase(text string, end int) bool {
	to := end + 20
	if to > len(text) {
		to = len(text)
	}
	tail := strings.ToLower(text[end:to])
	for _, phrase := range []string{"on delivery", "upon delivery", "at delivery", "when it arrives", "on arrival"} {
		if strings.Contains(tail, phrase) {
			return true
		}
	}
	return false
}

func shippingStateConfirmed(state string) bool {
	switch state {
	case "picked_up", "in_transit", "out_for_delivery", "shipped", "delivered":
		return true
	}
	return false
}

func deliveryStateLabel(state string) string {
	state = strings.TrimSpace(state)
	if state == "" {
		return "not available"
	}
	return state
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
