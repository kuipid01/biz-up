package billing

import (
	"fmt"
	"math/big"
	"strings"
)

// currencyExponent returns the number of minor units in one major unit.
func currencyExponent(currency string) int {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "JPY", "KRW", "VND", "CLP", "ISK", "UGX", "RWF", "XOF", "XAF":
		return 0
	case "KWD", "BHD", "OMR", "JOD", "TND", "LYD":
		return 3
	case "CLF", "UYW":
		return 4
	default:
		return 2
	}
}

func decimalScale(exponent int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil)
}

// mulDivRound multiplies, divides and rounds half up without float arithmetic.
func mulDivRound(a, b, denominator int64) int64 {
	if a == 0 || b == 0 || denominator == 0 {
		return 0
	}
	x := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	d := big.NewInt(denominator)
	if d.Sign() < 0 {
		d.Abs(d)
		x.Neg(x)
	}
	negative := x.Sign() < 0
	x.Abs(x)
	half := new(big.Int).Rsh(d, 1)
	x.Add(x, half)
	x.Quo(x, d)
	if negative {
		x.Neg(x)
	}
	if !x.IsInt64() {
		return 0
	}
	return x.Int64()
}

// providerNanosFromMinor converts a known provider cost in ledger minor units
// into the nanos representation used by rate cards.
func providerNanosFromMinor(minor int64, currency string) int64 {
	if minor <= 0 {
		return 0
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(9-currencyExponent(currency))), nil)
	value := new(big.Int).Mul(big.NewInt(minor), scale)
	if !value.IsInt64() {
		return 0
	}
	return value.Int64()
}

// providerChargeMinor converts a provider charge held in nanos of the
// provider's major currency into minor units of the ledger currency.
func providerChargeMinor(providerNanos, fxRateNanos int64, providerCurrency, ledgerCurrency string) (int64, error) {
	if providerNanos < 0 || fxRateNanos <= 0 {
		return 0, fmt.Errorf("invalid provider charge")
	}
	if strings.TrimSpace(providerCurrency) == "" {
		providerCurrency = ledgerCurrency
	}
	if strings.TrimSpace(ledgerCurrency) == "" {
		ledgerCurrency = "NGN"
	}
	exponent := currencyExponent(ledgerCurrency)
	denominator := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(18-exponent)), nil)
	x := new(big.Int).Mul(big.NewInt(providerNanos), big.NewInt(fxRateNanos))
	half := new(big.Int).Rsh(denominator, 1)
	x.Add(x, half)
	x.Quo(x, denominator)
	if !x.IsInt64() {
		return 0, fmt.Errorf("provider charge is outside the supported range")
	}
	return x.Int64(), nil
}

// quote applies a pricing rule to a provider cost. The merchant charge is
// always the provider cost plus the Biztika fee, except for fixed pricing where
// the fixed fee is the entire charge.
func quote(providerCostMinor int64, rule *PricingRule) (chargeMinor, feeMinor int64) {
	if rule == nil {
		return providerCostMinor, 0
	}
	switch rule.MarkupType {
	case "pass_through":
		chargeMinor = providerCostMinor
	case "fixed":
		chargeMinor = rule.FixedFeeMinor
		if chargeMinor == 0 {
			chargeMinor = providerCostMinor
		}
	case "hybrid":
		chargeMinor = providerCostMinor + mulDivRound(providerCostMinor, int64(rule.MarkupBPS), 10000) + rule.FixedFeeMinor
	default: // percentage
		chargeMinor = providerCostMinor + mulDivRound(providerCostMinor, int64(rule.MarkupBPS), 10000)
	}
	if rule.MinimumChargeMinor > 0 && chargeMinor < rule.MinimumChargeMinor {
		chargeMinor = rule.MinimumChargeMinor
	}
	if chargeMinor < 0 {
		chargeMinor = 0
	}
	if chargeMinor < providerCostMinor {
		// A configured minimum can never hide a provider loss.
		chargeMinor = providerCostMinor
	}
	return chargeMinor, chargeMinor - providerCostMinor
}
