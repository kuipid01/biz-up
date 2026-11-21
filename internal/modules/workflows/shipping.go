package workflows

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Provider status values. Every provider carries exactly one of these, so the
// same integration can never be presented as both "available" and "unsupported"
// at the same time.
//
//	connected      configured and operationally ready in its environment
//	setup_required configured, but the merchant still owes details (pickup
//	               address, parcel preset, ...)
//	error          configured, but this server cannot use the saved credentials
//	available      supported for this business and not configured yet
//	unsupported    adapter exists, but not for this lane/currency
//	coming_soon    no adapter on this server yet
const (
	ProviderStatusConnected     = "connected"
	ProviderStatusSetupRequired = "setup_required"
	ProviderStatusError         = "error"
	ProviderStatusAvailable     = "available"
	ProviderStatusUnsupported   = "unsupported"
	ProviderStatusComingSoon    = "coming_soon"
)

// ShippingProvider is a catalogue entry annotated with this business's state.
// Only providers that cover the store's country are returned, so a card the
// merchant sees is always something they could act on.
type ShippingProvider struct {
	Slug                 string   `json:"slug"`
	Name                 string   `json:"name"`
	Type                 string   `json:"type"`
	OriginCountries      []string `json:"origin_countries"`
	DestinationCountries []string `json:"destination_countries"`
	Capabilities         []string `json:"capabilities"`
	Currencies           []string `json:"currencies"`
	// IntegrationStatus is the catalogue's integration maturity at build time
	// ("live", "sandbox", "listed"). It describes the integration, not this
	// business: use Environment for the account actually in use.
	IntegrationStatus string `json:"integration_status"`
	AdapterReady      bool   `json:"adapter_ready"`
	// Connected means this business has configured the provider. It says
	// nothing about setup completeness or environment.
	Connected bool `json:"connected"`
	// Configured is the same fact under a clearer name, for clients that key
	// their copy off it.
	Configured      bool `json:"configured"`
	PlatformManaged bool `json:"platform_managed"`
	// Eligible is lane + currency + adapter support, independent of whether the
	// merchant configured or finished setting up the provider.
	Eligible bool `json:"eligible"`
	// Environment is the account the saved configuration talks to:
	// "sandbox", "production", or "" when nothing is configured (own fleet has
	// no external account).
	Environment string `json:"environment"`
	// SetupRequired is true when the merchant still owes details before this
	// provider can quote.
	SetupRequired bool `json:"setup_required"`
	// ProductionReady means configured, complete, and pointed at production.
	ProductionReady bool `json:"production_ready"`
	// Status is the single canonical state; see the constants above.
	Status string `json:"status"`
	// Problem explains an error status. It is empty for every other state.
	Problem string `json:"problem,omitempty"`
	// VerifiedAt is when the carrier was last reached successfully, if ever.
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
	Riders     int        `json:"riders"`
	// Reasons are support gaps (no adapter, currency mismatch). They are not
	// merchant setup steps.
	Reasons []string `json:"reasons"`
	// Warnings are the merchant's outstanding setup steps.
	Warnings []string `json:"warnings"`
	Notes    string   `json:"notes,omitempty"`
}

// ShippingCoverage describes what can actually be booked today: the origin
// countries with at least one adapter-ready provider, and the destinations each
// of them can reach. "Listed" providers never appear here.
type ShippingCoverage struct {
	OriginCountries []string            `json:"origin_countries"`
	Lanes           map[string][]string `json:"lanes"`
}

// ShippingProvidersView is the payload for GET /shipping/providers.
type ShippingProvidersView struct {
	Origin      string             `json:"origin"`
	Destination string             `json:"destination"`
	Currency    string             `json:"currency"`
	Country     string             `json:"country"`
	Coverage    ShippingCoverage   `json:"coverage"`
	Providers   []ShippingProvider `json:"providers"`
	// Eligible counts providers that support this lane and currency, whether or
	// not they are configured.
	Eligible int `json:"eligible"`
}

// shippingProviderInput is everything classification needs. Keeping it a plain
// struct makes the rules testable without a database.
type shippingProviderInput struct {
	Entry    ProviderCatalogueEntry
	State    Provider
	Riders   int
	Currency string
}

// ShippingProviders lists the providers that cover the business's own country.
// Carriers that cannot serve the store are filtered out instead of being shown
// with an explanation the merchant cannot act on.
func (s *Service) ShippingProviders(ctx context.Context, businessID uuid.UUID, origin, destination string) (*ShippingProvidersView, error) {
	country, currency, err := s.businessOrigin(ctx, businessID)
	if err != nil {
		return nil, err
	}
	origin = normaliseCountry(origin)
	destination = normaliseCountry(destination)
	if origin == "" {
		origin = country
	}
	if destination == "" {
		destination = origin
	}

	states, err := s.providerStates(ctx, businessID)
	if err != nil {
		return nil, err
	}
	riders, err := s.riderCount(ctx, businessID)
	if err != nil {
		return nil, err
	}

	entries := ProviderCatalogue()
	providers := make([]ShippingProvider, 0, len(entries))
	eligible := 0
	for _, entry := range entries {
		if !coversLane(entry, origin, destination) {
			continue
		}
		view := shippingProviderView(shippingProviderInput{
			Entry:    entry,
			State:    states[entry.Slug],
			Riders:   riders,
			Currency: currency,
		})
		if view.Eligible {
			eligible++
		}
		providers = append(providers, view)
	}

	sort.SliceStable(providers, func(i, j int) bool {
		if providers[i].Eligible != providers[j].Eligible {
			return providers[i].Eligible
		}
		return providers[i].Name < providers[j].Name
	})

	return &ShippingProvidersView{
		Origin:      origin,
		Destination: destination,
		Currency:    currency,
		Country:     country,
		Coverage:    buildCoverage(entries),
		Providers:   providers,
		Eligible:    eligible,
	}, nil
}

// shippingProviderView classifies one provider along independent axes:
// support (lane, currency, adapter), configuration (has the merchant set it
// up), environment (which account it talks to) and completeness (what the
// merchant still owes). Support never depends on configuration, which is what
// made a supported-but-unconfigured carrier look regionally unavailable.
func shippingProviderView(in shippingProviderInput) ShippingProvider {
	entry := in.Entry
	reasons := supportReasons(entry, in.Currency)
	supported := len(reasons) == 0

	configured := in.State.IsConnected
	if entry.Slug == ProviderBizUp {
		// Own fleet has no account to connect; riders are its configuration.
		configured = in.Riders > 0
	}

	warnings := make([]string, 0, 3)
	// Warnings are outstanding merchant setup on a provider that is already
	// configured. An unconfigured provider is "available", not half-set-up.
	if configured && entry.AdapterReady && entry.Slug != ProviderBizUp {
		warnings = append(warnings, bookingWarnings(entry.Slug, providerConfigMap(in.State))...)
	}

	problem := providerCredentialProblem(entry, in.State)
	environment := providerEnvironment(in.State)

	status := ProviderStatusAvailable
	switch {
	case !entry.AdapterReady:
		status = ProviderStatusComingSoon
	case !supported:
		status = ProviderStatusUnsupported
	case configured && problem != "":
		status = ProviderStatusError
	case configured && len(warnings) > 0:
		status = ProviderStatusSetupRequired
	case configured:
		status = ProviderStatusConnected
	}

	productionReady := false
	if status == ProviderStatusConnected {
		if entry.Slug == ProviderBizUp {
			// Own fleet is not an external integration; it needs no account.
			productionReady = true
		} else {
			productionReady = environment == "production"
		}
	}

	view := ShippingProvider{
		Slug:                 entry.Slug,
		Name:                 entry.Name,
		Type:                 entry.Type,
		OriginCountries:      nonNilStrings(entry.OriginCountries),
		DestinationCountries: nonNilStrings(entry.DestinationCountries),
		Capabilities:         nonNilStrings(entry.Capabilities),
		Currencies:           nonNilStrings(entry.Currencies),
		IntegrationStatus:    entry.IntegrationStatus,
		AdapterReady:         entry.AdapterReady,
		Connected:            in.State.IsConnected,
		Configured:           configured,
		PlatformManaged:      PlatformManaged(entry.Slug),
		Eligible:             supported,
		Environment:          environment,
		SetupRequired:        status == ProviderStatusSetupRequired,
		ProductionReady:      productionReady,
		Status:               status,
		Problem:              problem,
		Riders:               in.Riders,
		Reasons:              nonNilStrings(reasons),
		Warnings:             nonNilStrings(warnings),
		Notes:                entry.Notes,
	}
	if in.State.LastTestedAt != nil {
		verified := *in.State.LastTestedAt
		view.VerifiedAt = &verified
	}
	return view
}

// supportReasons is the single source of truth for whether a carrier can serve
// this merchant at all. Lane coverage is handled by filtering, so this reports
// adapter implementation and currency support only. Configuration and setup are
// deliberately absent: those are merchant actions, not support gaps.
func supportReasons(entry ProviderCatalogueEntry, currency string) []string {
	reasons := make([]string, 0, 2)
	if !entry.AdapterReady {
		reasons = append(reasons, "Adapter not available yet")
	}
	if currency != "" && !containsCurrency(entry.Currencies, currency) {
		reasons = append(reasons, fmt.Sprintf("Quotes in %s; your business is billed in %s", strings.Join(entry.Currencies, "/"), currency))
	}
	return reasons
}

// providerCredentialProblem reports a configuration this server cannot use.
// Only providers that need an external token can have one.
func providerCredentialProblem(entry ProviderCatalogueEntry, state Provider) string {
	if !entry.RequiresCredentials || !state.IsConnected {
		return ""
	}
	config := providerConfigMap(state)
	token, _ := config["api_token"].(string)
	if strings.TrimSpace(token) == "" {
		return "This carrier's credentials are missing on this server. Reconnect it before booking parcels."
	}
	return ""
}

// providerEnvironment reports which account this business talks to. Platform
// managed carriers follow the server's shipping mode; a merchant token that
// points at a sandbox host is sandbox. An unconfigured provider has no
// environment of its own.
func providerEnvironment(state Provider) string {
	if state.Slug == ProviderBizUp {
		return ""
	}
	if !state.IsConnected {
		return ""
	}
	if usesSharedCarrierAccount(state) {
		return platformShippingEnvironment(state.Slug)
	}
	config := providerConfigMap(state)
	if base, _ := config["base_url"].(string); strings.Contains(strings.ToLower(base), "sandbox") {
		return "sandbox"
	}
	if token, _ := config["api_token"].(string); strings.TrimSpace(token) != "" {
		return "production"
	}
	return ""
}

func coversLane(entry ProviderCatalogueEntry, origin, destination string) bool {
	if origin != "" && !containsCountry(entry.OriginCountries, origin) {
		return false
	}
	if destination != "" && !containsCountry(entry.DestinationCountries, destination) {
		return false
	}
	return true
}

func buildCoverage(entries []ProviderCatalogueEntry) ShippingCoverage {
	lanes := map[string][]string{}
	for _, entry := range entries {
		if !entry.AdapterReady {
			continue
		}
		for _, origin := range entry.OriginCountries {
			if !containsCountry(entry.DestinationCountries, origin) {
				continue
			}
			if !containsCountry(lanes[origin], origin) {
				lanes[origin] = append(lanes[origin], origin)
			}
		}
	}
	origins := make([]string, 0, len(lanes))
	for origin := range lanes {
		origins = append(origins, origin)
	}
	sort.Strings(origins)
	for origin := range lanes {
		sort.Strings(lanes[origin])
	}
	return ShippingCoverage{OriginCountries: origins, Lanes: lanes}
}

func (s *Service) businessOrigin(ctx context.Context, businessID uuid.UUID) (country, currency string, err error) {
	var row struct {
		Country  string
		Currency string
	}
	if err := s.repo.DB().WithContext(ctx).Table("businesses").
		Select("country, currency").
		Where("id = ?", businessID).
		Take(&row).Error; err != nil {
		return "", "", err
	}
	return normaliseCountry(row.Country), strings.ToUpper(strings.TrimSpace(row.Currency)), nil
}

func (s *Service) riderCount(ctx context.Context, businessID uuid.UUID) (int, error) {
	var count int64
	if err := s.repo.DB().WithContext(ctx).Table("automation_riders").
		Where("business_id = ? AND deleted_at IS NULL", businessID).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

func (s *Service) providerStates(ctx context.Context, businessID uuid.UUID) (map[string]Provider, error) {
	providers, err := s.ListProviders(ctx, businessID)
	if err != nil {
		return nil, err
	}
	states := make(map[string]Provider, len(providers))
	for _, p := range providers {
		states[p.Slug] = p
	}
	return states, nil
}

// nonNilStrings keeps JSON arrays as [] instead of null so clients never have to
// special-case a missing list.
func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func normaliseCountry(country string) string {
	return strings.ToUpper(strings.TrimSpace(country))
}

func containsCountry(list []string, country string) bool {
	for _, item := range list {
		if strings.EqualFold(item, country) {
			return true
		}
	}
	return false
}

func containsCurrency(list []string, currency string) bool {
	for _, item := range list {
		if strings.EqualFold(item, currency) {
			return true
		}
	}
	return false
}
