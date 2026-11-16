package wallets

import "strings"

// GatewayRouter picks a provider by the wallet's settlement currency. Paystack
// is used where it operates; DPO Pay covers the remaining English-speaking
// African markets and USD fallback.
type GatewayRouter struct {
	paystack Gateway
	dpo      Gateway
}

func NewGatewayRouter(paystack, dpo Gateway) *GatewayRouter {
	return &GatewayRouter{paystack: paystack, dpo: dpo}
}

func (r *GatewayRouter) ForCurrency(currency string) (string, Gateway) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	switch currency {
	case "NGN", "GHS", "KES", "ZAR":
		if r.paystack != nil && r.paystack.Configured() {
			return "paystack", r.paystack
		}
	}
	if r.dpo != nil && r.dpo.Configured() {
		return "dpo", r.dpo
	}
	if r.paystack != nil && r.paystack.Configured() {
		return "paystack", r.paystack
	}
	return "", nil
}

func (r *GatewayRouter) ForProvider(provider string) Gateway {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "paystack":
		return r.paystack
	case "dpo":
		return r.dpo
	default:
		return nil
	}
}
