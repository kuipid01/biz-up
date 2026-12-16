package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type CountryPricingOption struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
}

type LocalizedPlan struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Slug            string            `json:"slug"`
	Description     string            `json:"description"`
	BillingInterval string            `json:"billing_interval"`
	Currency        string            `json:"currency"`
	PriceMinor      int64             `json:"price_minor"`
	BaseCurrency    string            `json:"base_currency"`
	BasePriceMinor  int64             `json:"base_price_minor"`
	CountryCode     string            `json:"country_code"`
	CurrencySymbol  string            `json:"currency_symbol"`
	Active          bool              `json:"active"`
	Features        []string          `json:"features"`
	Entitlements    []PlanEntitlement `json:"entitlements,omitempty"`
}

type LocalizedPricing struct {
	Country          string                 `json:"country"`
	CountryName      string                 `json:"country_name"`
	Currency         string                 `json:"currency"`
	CurrencySymbol   string                 `json:"currency_symbol"`
	GDPPerCapitaUSD  float64                `json:"gdp_per_capita_usd"`
	GDPMultiplierBPS int64                  `json:"gdp_multiplier_bps"`
	Plans            []LocalizedPlan        `json:"plans"`
	Countries        []CountryPricingOption `json:"countries"`
	// Detected is true when the requested or detected country has its own
	// local pricing profile. RequiresCountry is true when no country was
	// supplied; the client must then ask the user to select a country instead
	// of showing a guessed currency. IsFallback is true when a country was
	// supplied but has no local profile, so clearly labelled USD fallback
	// prices are returned.
	Detected        bool `json:"detected"`
	RequiresCountry bool `json:"requires_country"`
	IsFallback      bool `json:"is_fallback"`
}

// currencySymbol returns the display symbol for currencies the pricing and
// payment implementation supports. Unknown currencies fall back to the ISO
// code, so a symbol never belongs to the wrong currency.
func currencySymbol(currency string) string {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "NGN":
		return "₦"
	case "KES":
		return "KSh"
	case "GHS":
		return "GH₵"
	case "ZAR":
		return "R"
	case "TZS":
		return "TSh"
	case "UGX":
		return "USh"
	case "RWF":
		return "FRw"
	case "ZMW":
		return "ZK"
	case "BWP":
		return "P"
	case "MUR":
		return "₨"
	case "USD":
		return "$"
	case "XOF":
		return "CFA"
	case "XAF":
		return "FCFA"
	case "EGP":
		return "E£"
	case "MAD":
		return "DH"
	case "ETB":
		return "Br"
	default:
		return strings.ToUpper(strings.TrimSpace(currency))
	}
}

// planFeatures turns stored plan entitlements into display labels for the
// public pricing API. The server owns this wording so pricing cards do not
// keep their own copy of plan limits.
func planFeatures(entitlements []PlanEntitlement) []string {
	type value struct {
		enabled *bool
		limit   *int
	}
	parsed := map[string]value{}
	for _, entitlement := range entitlements {
		var raw map[string]any
		if err := json.Unmarshal(entitlement.EntitlementValue, &raw); err != nil {
			continue
		}
		item := value{}
		if enabled, ok := raw["enabled"].(bool); ok {
			item.enabled = &enabled
		}
		if limit, ok := raw["limit"].(float64); ok {
			integer := int(limit)
			item.limit = &integer
		}
		parsed[entitlement.EntitlementKey] = item
	}
	features := make([]string, 0, len(parsed))
	plural := func(count int, singular, pluralForm string) string {
		if count == 1 {
			return fmt.Sprintf("1 %s", singular)
		}
		return fmt.Sprintf("Up to %d %s", count, pluralForm)
	}
	if item, ok := parsed["workspaces"]; ok && item.limit != nil && *item.limit > 0 {
		if *item.limit == 1 {
			features = append(features, "1 workspace")
		} else {
			features = append(features, plural(*item.limit, "workspace", "workspaces"))
		}
	}
	if item, ok := parsed["staff_seats"]; ok && item.limit != nil && *item.limit > 0 {
		features = append(features, plural(*item.limit, "team seat", "team seats"))
	}
	if item, ok := parsed["whatsapp_connections"]; ok && item.limit != nil && *item.limit > 0 {
		features = append(features, plural(*item.limit, "WhatsApp connection", "WhatsApp connections"))
	}
	if item, ok := parsed["team_inbox"]; ok && item.enabled != nil && *item.enabled {
		features = append(features, "Shared team inbox")
	}
	if item, ok := parsed["advanced_analytics"]; ok && item.enabled != nil && *item.enabled {
		features = append(features, "Advanced analytics")
	}
	if item, ok := parsed["advanced_workflow_builder"]; ok && item.enabled != nil && *item.enabled {
		features = append(features, "Advanced workflow builder")
	}
	if item, ok := parsed["priority_support"]; ok && item.enabled != nil && *item.enabled {
		features = append(features, "Priority support")
	}
	return features
}

// gdpMultiplierBPS prices richer markets above the NGN base and poorer markets
// below it. Nigeria's $1,620 GDP per capita is the base; every $1,000 difference
// moves the price by 5 percentage points, capped between 0.85x and 1.60x.
func gdpMultiplierBPS(gdpPerCapitaUSD float64) int64 {
	if gdpPerCapitaUSD <= 0 {
		return 10_000
	}
	bps := 10_000 + (gdpPerCapitaUSD-1_620)*0.5
	if bps < 8_500 {
		bps = 8_500
	}
	if bps > 16_000 {
		bps = 16_000
	}
	return int64(bps + 0.5)
}

func pow10Int64(exponent int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil)
}

// convertMinor converts between currencies using the stored NGN-per-base rate.
func convertMinor(amountMinor int64, fromCurrency, toCurrency string, rateNanos int64) (int64, error) {
	fromCurrency = strings.ToUpper(strings.TrimSpace(fromCurrency))
	toCurrency = strings.ToUpper(strings.TrimSpace(toCurrency))
	if amountMinor == 0 {
		return 0, nil
	}
	if fromCurrency == toCurrency {
		return amountMinor, nil
	}
	if fromCurrency != "NGN" || toCurrency == "NGN" {
		return 0, fmt.Errorf("unsupported plan conversion from %s to %s", fromCurrency, toCurrency)
	}
	if rateNanos <= 0 {
		return 0, fmt.Errorf("missing FX rate for %s", toCurrency)
	}
	fromExponent := currencyExponent(fromCurrency)
	toExponent := currencyExponent(toCurrency)
	numerator := new(big.Int).Mul(big.NewInt(amountMinor), pow10Int64(toExponent+9))
	denominator := new(big.Int).Mul(pow10Int64(fromExponent), big.NewInt(rateNanos))
	quotient, remainder := new(big.Int).QuoRem(numerator, denominator, new(big.Int))
	if new(big.Int).Mul(remainder, big.NewInt(2)).Cmp(denominator) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return 0, fmt.Errorf("localized plan price is too large")
	}
	return quotient.Int64(), nil
}

func roundPriceMinor(amount int64) int64 {
	const step = 100
	if amount <= 0 {
		return 0
	}
	remainder := amount % step
	rounded := amount - remainder
	if remainder >= step/2 {
		rounded += step
	}
	if rounded < step {
		return step
	}
	return rounded
}

func (s *Service) LocalizedPlansForBusiness(ctx context.Context, businessID uuid.UUID) ([]LocalizedPlan, string, error) {
	country, err := s.repo.BusinessCountry(ctx, businessID)
	if err != nil {
		return nil, "", err
	}
	pricing, err := s.LocalizedPlans(ctx, country)
	if err != nil {
		return nil, "", err
	}
	return pricing.Plans, pricing.Country, nil
}

func (s *Service) localizedPlanForBusiness(ctx context.Context, businessID, planID uuid.UUID) (*LocalizedPlan, error) {
	plans, _, err := s.LocalizedPlansForBusiness(ctx, businessID)
	if err != nil {
		return nil, err
	}
	for i := range plans {
		if plans[i].ID == planID.String() {
			return &plans[i], nil
		}
	}
	return nil, apperrors.NotFound(fmt.Errorf("subscription plan not found"))
}

func (s *Service) LocalizedPlans(ctx context.Context, requestedCountry string) (*LocalizedPricing, error) {
	profiles, err := s.repo.CountryPricingProfiles(ctx, true)
	if err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return nil, fmt.Errorf("no country pricing profiles configured")
	}
	byCode := make(map[string]CountryPricingProfile, len(profiles))
	countries := make([]CountryPricingOption, 0, len(profiles))
	for _, profile := range profiles {
		byCode[profile.CountryCode] = profile
		countries = append(countries, CountryPricingOption{
			Code: profile.CountryCode, Name: profile.CountryName, Currency: profile.Currency,
		})
	}
	requestedCountry = strings.ToUpper(strings.TrimSpace(requestedCountry))
	// No country information: never guess USD or another currency. The client
	// asks the user to pick a country from Countries.
	if requestedCountry == "" {
		return &LocalizedPricing{Countries: countries, Plans: []LocalizedPlan{}, RequiresCountry: true}, nil
	}
	profile, ok := byCode[requestedCountry]
	detected := ok
	isFallback := false
	if !ok {
		// A country was supplied but has no local profile: use the USD fallback
		// profile when one exists and label it as a fallback.
		profile, ok = byCode["US"]
		if !ok {
			return &LocalizedPricing{
				Country: requestedCountry, Countries: countries, Plans: []LocalizedPlan{}, RequiresCountry: true,
			}, nil
		}
		isFallback = true
	}

	plans, err := s.repo.ListPlans(ctx, true)
	if err != nil {
		return nil, err
	}
	fxRate := int64(1_000_000_000)
	if profile.Currency != "NGN" {
		fx, err := s.repo.FXRateFor(ctx, profile.Currency, time.Now().UTC())
		if err != nil {
			return nil, fmt.Errorf("load FX rate for %s: %w", profile.Currency, err)
		}
		fxRate = fx.RateNanos
	}
	multiplier := gdpMultiplierBPS(profile.GDPPerCapitaUSD)
	localized := make([]LocalizedPlan, 0, len(plans))
	for _, plan := range plans {
		baseMinor := plan.PriceMinor
		if strings.ToUpper(plan.Currency) != "NGN" {
			return nil, fmt.Errorf("plan %s uses unsupported base currency %s", plan.Slug, plan.Currency)
		}
		adjustedNGN := roundPriceMinor(baseMinor * multiplier / 10_000)
		priceMinor, err := convertMinor(adjustedNGN, "NGN", profile.Currency, fxRate)
		if err != nil {
			return nil, err
		}
		countryCode := profile.CountryCode
		if isFallback {
			countryCode = requestedCountry
		}
		localized = append(localized, LocalizedPlan{
			ID: plan.ID.String(), Name: plan.Name, Slug: plan.Slug, Description: plan.Description,
			BillingInterval: plan.BillingInterval, Currency: profile.Currency,
			CurrencySymbol: currencySymbol(profile.Currency),
			PriceMinor:     roundPriceMinor(priceMinor), BaseCurrency: plan.Currency, BasePriceMinor: baseMinor,
			CountryCode: countryCode, Active: plan.Active, Features: planFeatures(plan.Entitlements),
			Entitlements: plan.Entitlements,
		})
	}
	countryName := profile.CountryName
	if isFallback {
		countryName = ""
	}
	return &LocalizedPricing{
		Country: requestedCountry, CountryName: countryName, Currency: profile.Currency,
		CurrencySymbol:  currencySymbol(profile.Currency),
		GDPPerCapitaUSD: profile.GDPPerCapitaUSD, GDPMultiplierBPS: multiplier,
		Plans: localized, Countries: countries,
		Detected: detected, IsFallback: isFallback,
	}, nil
}
