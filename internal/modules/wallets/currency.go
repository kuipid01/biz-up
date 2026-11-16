package wallets

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
)

func currencyExponent(currency string) int {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0
	case "BHD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3
	default:
		return 2
	}
}

func pow10(exponent int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil)
}

// convertFromNGN converts an NGN minor-unit amount into the local currency
// using the stored NGN-per-local rate.
func convertFromNGN(amountMinor int64, toCurrency string, rateNanos int64) (int64, error) {
	toCurrency = strings.ToUpper(strings.TrimSpace(toCurrency))
	if toCurrency == "NGN" || amountMinor == 0 {
		return amountMinor, nil
	}
	if rateNanos <= 0 {
		return 0, fmt.Errorf("missing FX rate for %s", toCurrency)
	}
	numerator := new(big.Int).Mul(big.NewInt(amountMinor), pow10(currencyExponent(toCurrency)+9))
	denominator := new(big.Int).Mul(pow10(2), big.NewInt(rateNanos))
	quotient, remainder := new(big.Int).QuoRem(numerator, denominator, new(big.Int))
	if new(big.Int).Mul(remainder, big.NewInt(2)).Cmp(denominator) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return 0, fmt.Errorf("converted amount is too large")
	}
	return quotient.Int64(), nil
}

func (r *Repository) BusinessCurrency(ctx context.Context, businessID uuid.UUID) string {
	var row struct{ Currency string }
	if err := r.db.WithContext(ctx).Table("businesses").Select("currency").
		Where("id = ?", businessID).Scan(&row).Error; err != nil {
		return "NGN"
	}
	currency := strings.ToUpper(strings.TrimSpace(row.Currency))
	if currency == "" {
		return "NGN"
	}
	return currency
}

func (r *Repository) NGNPerCurrency(ctx context.Context, currency string, at time.Time) (int64, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "NGN" {
		return 1_000_000_000, nil
	}
	var row struct{ RateNanos int64 }
	err := r.db.WithContext(ctx).Table("fx_rates").
		Select("rate_nanos").
		Where("base_currency = ? AND quote_currency = 'NGN' AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?)", currency, at, at).
		Order("effective_from DESC").
		Scan(&row).Error
	if err != nil {
		return 0, err
	}
	if row.RateNanos <= 0 {
		return 0, fmt.Errorf("no FX rate is configured for %s", currency)
	}
	return row.RateNanos, nil
}
