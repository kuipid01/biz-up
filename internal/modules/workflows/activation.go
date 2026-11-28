package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Biztika holds the carrier accounts, so a merchant never pastes an API key. The
// keys live in the server environment; SHIPPING_MODE selects the live or
// sandbox pair, falling back to whichever is present.
func shippingMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SHIPPING_MODE"))) {
	case "test", "sandbox":
		return "sandbox"
	default:
		return "live"
	}
}

func platformEnv(liveKey, sandboxKey string) string {
	if shippingMode() == "sandbox" {
		if value := strings.TrimSpace(os.Getenv(sandboxKey)); value != "" {
			return value
		}
		return strings.TrimSpace(os.Getenv(liveKey))
	}
	if value := strings.TrimSpace(os.Getenv(liveKey)); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv(sandboxKey))
}

// platformProviderCredentials returns the platform-held credentials for a
// provider, or false when this server cannot run it at all.
func platformProviderCredentials(slug string) (map[string]any, bool) {
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case ProviderShipbubble:
		token := platformEnv("SHIPBUBBLE_LIVE_API_KEY", "SHIPBUBBLE_SANDBOX_API_KEY")
		if token == "" {
			return nil, false
		}
		return map[string]any{"api_token": token, "platform_managed": true}, true
	case ProviderTerminalAfrica:
		// The sandbox key only works against the sandbox host, so the host has to
		// travel with the key instead of always defaulting to production.
		if shippingMode() == "sandbox" {
			if token := strings.TrimSpace(os.Getenv("TERMINAL_AFRICA_SANDBOX_API_KEY")); token != "" {
				base := strings.TrimSpace(os.Getenv("TERMINAL_AFRICA_SANDBOX_BASE_URL"))
				if base == "" {
					base = "https://sandbox.terminal.africa/v1"
				}
				return map[string]any{
					"api_token":        token,
					"base_url":         strings.TrimRight(base, "/"),
					"platform_managed": true,
				}, true
			}
		}
		token := platformEnv("TERMINAL_AFRICA_LIVE_API_KEY", "TERMINAL_AFRICA_SANDBOX_API_KEY")
		if token == "" {
			return nil, false
		}
		return map[string]any{"api_token": token, "platform_managed": true}, true
	default:
		return nil, false
	}
}

// PlatformManaged reports whether activation is possible without the merchant
// supplying credentials.
func PlatformManaged(slug string) bool {
	_, ok := platformProviderCredentials(slug)
	return ok
}

// platformShippingEnvironment reports the account the platform credentials
// actually point at, using the same fallback order as platformEnv. A live
// deployment that only holds a sandbox key is therefore reported as sandbox
// instead of being advertised as production.
func platformShippingEnvironment(slug string) string {
	creds, ok := platformProviderCredentials(slug)
	if !ok {
		return ""
	}
	if base, _ := creds["base_url"].(string); strings.Contains(strings.ToLower(base), "sandbox") {
		return "sandbox"
	}
	sandbox := shippingMode() == "sandbox"
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case ProviderShipbubble:
		if sandbox && strings.TrimSpace(os.Getenv("SHIPBUBBLE_SANDBOX_API_KEY")) != "" {
			return "sandbox"
		}
		if strings.TrimSpace(os.Getenv("SHIPBUBBLE_LIVE_API_KEY")) == "" {
			return "sandbox"
		}
	case ProviderTerminalAfrica:
		if sandbox && strings.TrimSpace(os.Getenv("TERMINAL_AFRICA_SANDBOX_API_KEY")) != "" {
			return "sandbox"
		}
		if strings.TrimSpace(os.Getenv("TERMINAL_AFRICA_LIVE_API_KEY")) == "" {
			return "sandbox"
		}
	default:
		return ""
	}
	return "production"
}

func catalogueEntry(slug string) (ProviderCatalogueEntry, bool) {
	for _, entry := range ProviderCatalogue() {
		if entry.Slug == slug {
			return entry, true
		}
	}
	return ProviderCatalogueEntry{}, false
}

// ActivateProvider switches on a platform-managed carrier: it verifies the
// platform account is reachable, marks the provider connected, and returns what
// (if anything) the merchant still has to fill in before quoting works.
func (s *Service) ActivateProvider(ctx context.Context, businessID uuid.UUID, slug string) (*Provider, string, []string, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	entry, ok := catalogueEntry(slug)
	if !ok || !entry.AdapterReady {
		return nil, "", nil, apperrors.Invalid(fmt.Errorf("provider %q cannot be activated", slug))
	}
	if _, ok := platformProviderCredentials(slug); !ok {
		return nil, "", nil, apperrors.Invalid(fmt.Errorf("%s is not available on this server yet", entry.Name))
	}

	existing, err := s.repo.EnsureProvider(ctx, businessID, slug, entry.Name)
	if err != nil {
		return nil, "", nil, err
	}
	effective := providerConfigMap(*existing)
	adapter, err := newDeliveryAdapter(slug, effective, s.repo.DB())
	if err != nil {
		return nil, "", nil, apperrors.Invalid(err)
	}
	message, err := adapter.Test(ctx)
	if err != nil {
		return nil, "", nil, classifiedOrUnavailable(fmt.Errorf("%s could not be activated: %w", entry.Name, err))
	}

	// Only merchant-owned settings and the flag are persisted; platform keys stay
	// in the environment and are merged at call time.
	stored := storedProviderConfig(*existing)
	stored["platform_managed"] = true
	stored["activated_at"] = time.Now().UTC().Format(time.RFC3339)
	s.subscribeDeliveryWebhook(ctx, slug, effective, stored)

	provider, err := s.repo.SetProviderConnection(ctx, businessID, slug, entry.Name, true, stored)
	if err != nil {
		return nil, "", nil, err
	}
	return provider, message, bookingWarnings(slug, effective), nil
}

// ProviderSetupOptions lists the addresses, categories and parcels saved on the
// provider account so the merchant can pick from them instead of typing codes.
func (s *Service) ProviderSetupOptions(ctx context.Context, businessID uuid.UUID, slug string, refresh bool) (*ProviderSetup, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	name := providerNames[slug]
	if name == "" {
		name = slug
	}
	provider, err := s.repo.EnsureProvider(ctx, businessID, slug, name)
	if err != nil {
		return nil, err
	}
	discoverer, err := newProviderDiscoverer(slug, providerConfigMap(*provider))
	if err != nil {
		return nil, apperrors.Invalid(err)
	}

	cached, hasCache := readProviderSetupCache(*provider)
	// Serve the last good lists immediately. Stale data is refreshed in the
	// background so opening the setup sheet never waits on a slow carrier.
	if hasCache && !refresh {
		// A cached warning means the last read produced no usable list (parcels
		// timed out). Retry quietly instead of showing that state for days.
		if cached.needsRefresh(time.Now()) {
			s.refreshProviderSetup(ctx, businessID, slug, *provider, cached)
		}
		setup := scopeProviderSetup(*provider, cached.setup())
		setup.WebhookURL = s.carrierWebhookURL(slug)
		return &setup, nil
	}

	setup, err := discoverer.Discover(ctx)
	if err != nil {
		return nil, classifiedOrUnavailable(fmt.Errorf("could not read %s setup options: %w", slug, err))
	}
	// A manual refresh replaces the cache with what the carrier returned now;
	// only the background refresh keeps old parcels around when that one call
	// fails. This is what makes "Refresh" mean discard and re-read.
	previous := cached
	if refresh {
		previous = cachedProviderSetup{}
	}
	s.saveProviderSetupCache(ctx, businessID, slug, previous, setup)
	scoped := scopeProviderSetup(*provider, setup)
	scoped.WebhookURL = s.carrierWebhookURL(slug)
	return &scoped, nil
}

// usesSharedCarrierAccount reports whether carrier calls for this business run
// on Biztika's own platform account rather than one the merchant connected.
func usesSharedCarrierAccount(provider Provider) bool {
	if _, ok := platformProviderCredentials(provider.Slug); !ok {
		return false
	}
	if len(provider.Config) == 0 {
		return true
	}
	var stored map[string]any
	if err := json.Unmarshal(provider.Config, &stored); err != nil {
		return true
	}
	token, _ := stored["api_token"].(string)
	return strings.TrimSpace(token) == ""
}

// scopeProviderSetup drops addresses that belong to the carrier account rather
// than this merchant. On a shared platform account that list holds every
// business's pickups, so showing it would let one merchant see another's saved
// addresses (and pick one). Merchants still pick from their own saved
// addresses; Biztika creates the carrier-side copy on save.
func scopeProviderSetup(provider Provider, setup ProviderSetup) ProviderSetup {
	// Caches written before the field existed still need to say which preset
	// kind the carrier uses, otherwise an empty parcel list reads as "this
	// carrier has categories" and the sheet shows the wrong selector.
	setup.ParcelMode = setup.ParcelMode || providerParcelMode(provider.Slug)
	if !usesSharedCarrierAccount(provider) {
		return setup
	}
	setup.Addresses = nil
	return setup
}

// providerParcelMode says which preset kind a carrier prices shipments with.
func providerParcelMode(slug string) bool {
	return strings.ToLower(strings.TrimSpace(slug)) == ProviderTerminalAfrica
}

// ShippingSetupInput is what the setup sheet collects: one pickup address, one
// package preset, and an optional address per delivery zone.
type ShippingSetupInput struct {
	Pickup  string            `json:"pickup"`
	Package string            `json:"package"`
	Zones   map[string]string `json:"zones"`
}

// SaveProviderSetup verifies the platform account, stores the merchant's picks
// and returns what (if anything) is still missing before quoting works.
func (s *Service) SaveProviderSetup(ctx context.Context, businessID uuid.UUID, slug string, input ShippingSetupInput) (*Provider, []string, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	entry, ok := catalogueEntry(slug)
	if !ok || !entry.AdapterReady {
		return nil, nil, apperrors.Invalid(fmt.Errorf("provider %q cannot be configured", slug))
	}
	if strings.TrimSpace(input.Pickup) == "" {
		return nil, nil, apperrors.Invalid(fmt.Errorf("choose a pickup address"))
	}

	existing, err := s.repo.EnsureProvider(ctx, businessID, slug, entry.Name)
	if err != nil {
		return nil, nil, err
	}
	effective := providerConfigMap(*existing)
	adapter, err := newDeliveryAdapter(slug, effective, s.repo.DB())
	if err != nil {
		return nil, nil, apperrors.Invalid(err)
	}
	if _, err := adapter.Test(ctx); err != nil {
		return nil, nil, classifiedOrUnavailable(fmt.Errorf("%s could not be verified: %w", entry.Name, err))
	}

	stored := storedProviderConfig(*existing)
	// Setup values may point at a Biztika saved address; the carrier id is created
	// on demand and cached, so one saved address serves every carrier.
	resolve := s.storeRefResolver(ctx, businessID, adapter, stored)
	pickup, err := resolve(input.Pickup)
	if err != nil {
		return nil, nil, err
	}
	switch slug {
	case ProviderShipbubble:
		sender, convErr := strconv.Atoi(strings.TrimSpace(pickup))
		if convErr != nil || sender <= 0 {
			return nil, nil, apperrors.Invalid(fmt.Errorf("pick a valid shipbubble pickup address"))
		}
		stored["sender_address_code"] = sender
		if strings.TrimSpace(input.Package) != "" {
			category, catErr := strconv.Atoi(strings.TrimSpace(input.Package))
			if catErr != nil || category <= 0 {
				return nil, nil, apperrors.Invalid(fmt.Errorf("pick a valid shipbubble package category"))
			}
			stored["category_id"] = category
		}
		codes := map[string]int{}
		for zone, code := range input.Zones {
			resolved, resolveErr := resolve(code)
			if resolveErr != nil {
				return nil, nil, resolveErr
			}
			value, convErr := strconv.Atoi(strings.TrimSpace(resolved))
			if convErr != nil || value <= 0 {
				continue
			}
			codes[zone] = value
		}
		if len(codes) > 0 {
			stored["receiver_address_codes"] = codes
		}
	case ProviderTerminalAfrica:
		stored["pickup_address"] = strings.TrimSpace(pickup)
		if strings.TrimSpace(input.Package) != "" {
			stored["parcel_id"] = strings.TrimSpace(input.Package)
		}
		addresses := map[string]string{}
		for zone, address := range input.Zones {
			if strings.TrimSpace(address) == "" {
				continue
			}
			resolved, resolveErr := resolve(address)
			if resolveErr != nil {
				return nil, nil, resolveErr
			}
			addresses[zone] = strings.TrimSpace(resolved)
		}
		if len(addresses) > 0 {
			stored["delivery_addresses"] = addresses
		}
	default:
		return nil, nil, apperrors.Invalid(fmt.Errorf("%s needs no setup", entry.Name))
	}
	stored["platform_managed"] = true

	provider, err := s.repo.SetProviderConnection(ctx, businessID, slug, entry.Name, true, stored)
	if err != nil {
		return nil, nil, err
	}
	return provider, bookingWarnings(slug, providerConfigMap(*provider)), nil
}

// CreateProviderAddress registers a new address on the carrier account so the
// merchant never has to leave Biztika to add a pickup point.
func (s *Service) CreateProviderAddress(ctx context.Context, businessID uuid.UUID, slug string, input AddressInput) (*ProviderAddress, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	entry, ok := catalogueEntry(slug)
	if !ok || !entry.AdapterReady {
		return nil, apperrors.Invalid(fmt.Errorf("provider %q cannot store addresses", slug))
	}
	switch {
	case strings.TrimSpace(input.Name) == "":
		return nil, apperrors.Invalid(fmt.Errorf("add the contact name for this address"))
	case strings.TrimSpace(input.Phone) == "":
		return nil, apperrors.Invalid(fmt.Errorf("add a phone number for this address"))
	case strings.TrimSpace(input.Address) == "":
		return nil, apperrors.Invalid(fmt.Errorf("add the street address"))
	case strings.TrimSpace(input.City) == "":
		return nil, apperrors.Invalid(fmt.Errorf("add the city"))
	case strings.TrimSpace(input.State) == "":
		return nil, apperrors.Invalid(fmt.Errorf("add the state"))
	}
	if slug == ProviderShipbubble && strings.TrimSpace(input.Email) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("shipbubble needs an email for each address"))
	}
	if strings.TrimSpace(input.Country) == "" {
		input.Country = "NG"
	}
	// Carriers reject local numbers; send the international form.
	input.Phone = normalizePhone(input.Country, input.Phone)

	provider, err := s.repo.EnsureProvider(ctx, businessID, slug, entry.Name)
	if err != nil {
		return nil, err
	}
	adapter, err := newDeliveryAdapter(slug, providerConfigMap(*provider), s.repo.DB())
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	creator, ok := adapter.(addressCreator)
	if !ok {
		return nil, apperrors.Invalid(fmt.Errorf("%s does not support adding addresses from here", entry.Name))
	}
	address, err := creator.CreateAddress(ctx, input)
	if err != nil {
		return nil, classifiedOrUnavailable(fmt.Errorf("%s could not save that address: %w", entry.Name, err))
	}
	return &address, nil
}

// DeactivateProvider switches a carrier off without touching its saved settings.
func (s *Service) DeactivateProvider(ctx context.Context, businessID uuid.UUID, slug string) (*Provider, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	entry, ok := catalogueEntry(slug)
	if !ok {
		return nil, apperrors.Invalid(fmt.Errorf("provider %q is unknown", slug))
	}
	return s.repo.SetProviderConnected(ctx, businessID, slug, entry.Name, false)
}

// bookingWarnings lists what a connected provider still needs from the merchant
// before it can quote. Activation succeeds without these; quoting does not.
func bookingWarnings(slug string, cfg map[string]any) []string {
	warnings := make([]string, 0, 3)
	switch slug {
	case ProviderShipbubble:
		var c shipbubbleConfig
		decodeProviderConfig(cfg, &c)
		if c.SenderAddressCode <= 0 {
			warnings = append(warnings, "Add the pickup address you registered on Shipbubble")
		}
		if c.ReceiverAddressCode <= 0 && len(c.ZoneAddressCodes) == 0 {
			warnings = append(warnings, "Add a receiver address for your delivery zones")
		}
		if c.CategoryID <= 0 {
			warnings = append(warnings, "Choose a Shipbubble package category")
		}
	case ProviderTerminalAfrica:
		var c terminalAfricaConfig
		decodeProviderConfig(cfg, &c)
		if strings.TrimSpace(c.PickupAddress) == "" {
			warnings = append(warnings, "Add your pickup address")
		}
		if strings.TrimSpace(c.ParcelID) == "" {
			warnings = append(warnings, "Save a parcel preset (size and category)")
		}
		if strings.TrimSpace(c.DeliveryAddress) == "" && len(c.ZoneAddresses) == 0 {
			warnings = append(warnings, "Add a delivery address for your zones")
		}
	}
	return warnings
}

func decodeProviderConfig(cfg map[string]any, target any) {
	if len(cfg) == 0 {
		return
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return
	}
	_ = json.Unmarshal(encoded, target)
}

// storedProviderConfig is what the business itself saved, without the platform
// keys that are merged in at call time.
func storedProviderConfig(provider Provider) map[string]any {
	stored := map[string]any{}
	if len(provider.Config) > 0 {
		_ = json.Unmarshal(provider.Config, &stored)
	}
	delete(stored, "api_token")
	delete(stored, "platform_managed")
	delete(stored, "activated_at")
	return stored
}
