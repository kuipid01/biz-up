package workflows

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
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
	IntegrationStatus    string   `json:"integration_status"`
	AdapterReady         bool     `json:"adapter_ready"`
	RequiresCredentials  bool     `json:"requires_credentials"`
	Connected            bool     `json:"connected"`
	PlatformManaged      bool     `json:"platform_managed"`
	Eligible             bool     `json:"eligible"`
	Riders               int      `json:"riders"`
	Reasons              []string `json:"reasons"`
	Warnings             []string `json:"warnings"`
	Notes                string   `json:"notes,omitempty"`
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
	Eligible    int                `json:"eligible"`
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
			RequiresCredentials:  entry.RequiresCredentials,
			Connected:            states[entry.Slug].IsConnected,
			PlatformManaged:      PlatformManaged(entry.Slug),
			Notes:                entry.Notes,
		}
		if entry.Slug == ProviderBizUp {
			view.Riders = riders
			if riders == 0 {
				view.Warnings = append(view.Warnings, "Add at least one rider")
			}
		}
		if view.Connected && entry.AdapterReady {
			view.Warnings = append(view.Warnings, bookingWarnings(entry.Slug, providerConfigMap(states[entry.Slug]))...)
		}
		view.Warnings = nonNilStrings(view.Warnings)
		view.Reasons = append(shippingLockReasons(entry, view.Connected, currency), view.Warnings...)
		view.Eligible = len(view.Reasons) == 0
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

// shippingLockReasons is the single source of truth for eligibility. Lane
// coverage is handled by filtering, so only the states a merchant can change
// are reported here.
func shippingLockReasons(entry ProviderCatalogueEntry, connected bool, currency string) []string {
	reasons := make([]string, 0, 3)
	if !entry.AdapterReady {
		reasons = append(reasons, "Adapter not available yet")
	}
	if currency != "" && !containsCurrency(entry.Currencies, currency) {
		reasons = append(reasons, fmt.Sprintf("Quotes in %s; your wallet is %s", strings.Join(entry.Currencies, "/"), currency))
	}
	if entry.RequiresCredentials && !connected {
		reasons = append(reasons, "Not activated yet")
	}
	return reasons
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
