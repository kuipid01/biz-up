package workflows

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	ProviderShipbubble     = "shipbubble"
	ProviderBizUp          = "bizup"
	ProviderTerminalAfrica = "terminal_africa"
)

// terminalAfricaBaseURL is overridable for tests. Credentials may also set
// base_url to target https://sandbox.terminal.africa/v1 explicitly.
var terminalAfricaBaseURL = func() string {
	if base := strings.TrimSpace(os.Getenv("TERMINAL_AFRICA_BASE_URL")); base != "" {
		return strings.TrimRight(base, "/")
	}
	return "https://api.terminal.africa/v1"
}()

// shipbubbleAPIBase is a variable so tests can point the adapter at a local
// server without changing production behaviour. SHIPBUBBLE_API_URL can also
// target the documented sandbox host.
var shipbubbleAPIBase = func() string {
	if base := strings.TrimSpace(os.Getenv("SHIPBUBBLE_API_URL")); base != "" {
		return strings.TrimRight(base, "/")
	}
	return "https://api.shipbubble.com/v1"
}()

// DeliveryQuoteRequest is what the engine knows at quote time.
type DeliveryQuoteRequest struct {
	Zone            string
	OrderTotalMinor int64
}

// deliveryAdapter is the provider-neutral contract. A provider is only
// advertised as connectable when an adapter exists for its slug.
type deliveryAdapter interface {
	Slug() string
	Test(ctx context.Context) (string, error)
	Quote(ctx context.Context, businessID uuid.UUID, req DeliveryQuoteRequest) ([]Quote, error)
	Book(ctx context.Context, businessID uuid.UUID, quote quotePayload) (map[string]any, error)
}

// ProviderCatalogueEntry lists a carrier or aggregator we can offer. Listing a
// provider is not the same as having an adapter: only AdapterReady entries can
// be connected and booked. Coverage is split by lane so the UI can answer
// "can this provider move a parcel from A to B" instead of guessing from a
// single country list.
type ProviderCatalogueEntry struct {
	Slug                 string   `json:"slug"`
	Name                 string   `json:"name"`
	Type                 string   `json:"type"`
	Countries            []string `json:"countries"`
	OriginCountries      []string `json:"origin_countries"`
	DestinationCountries []string `json:"destination_countries"`
	Capabilities         []string `json:"capabilities"`
	Currencies           []string `json:"currencies"`
	IntegrationStatus    string   `json:"integration_status"`
	AdapterReady         bool     `json:"adapter_ready"`
	RequiresCredentials  bool     `json:"requires_credentials"`
	Notes                string   `json:"notes,omitempty"`
}

const (
	IntegrationLive    = "live"
	IntegrationSandbox = "sandbox"
	IntegrationListed  = "listed"
)

func ProviderCatalogue() []ProviderCatalogueEntry {
	ng := []string{"NG"}
	za := []string{"ZA"}
	gh := []string{"GH"}
	ke := []string{"KE"}
	panAfrican := []string{"NG", "GH", "KE", "ZA"}
	return []ProviderCatalogueEntry{
		{Slug: ProviderShipbubble, Name: "Shipbubble", Type: "aggregator", Countries: ng,
			OriginCountries: ng, DestinationCountries: ng,
			Capabilities: []string{"quote", "book"}, Currencies: []string{"NGN"},
			IntegrationStatus: IntegrationSandbox, AdapterReady: true, RequiresCredentials: true,
			Notes: "Live rates and labels; wallet-funded account. Nigeria only."},
		{Slug: ProviderBizUp, Name: "Your riders", Type: "own_fleet", Countries: ng,
			OriginCountries: ng, DestinationCountries: ng,
			Capabilities: []string{"quote", "book"}, Currencies: []string{"NGN"},
			IntegrationStatus: IntegrationLive, AdapterReady: true,
			Notes: "You add the riders and set what each zone costs; no external account."},
		{Slug: ProviderTerminalAfrica, Name: "Terminal Africa", Type: "aggregator", Countries: ng,
			OriginCountries: ng, DestinationCountries: ng,
			Capabilities: []string{"quote", "book", "track"}, Currencies: []string{"NGN"},
			IntegrationStatus: IntegrationSandbox, AdapterReady: true, RequiresCredentials: true,
			Notes: "Live rates, pickup booking and tracking; DHL, GIGL, Fez, UPS and local riders."},
		{Slug: "sendbox", Name: "Sendbox", Type: "aggregator", Countries: ng,
			OriginCountries: ng, DestinationCountries: ng, Currencies: []string{"NGN"},
			IntegrationStatus: IntegrationListed, Notes: "Local and international couriers."},
		{Slug: "bobgo", Name: "Bob Go (uAfrica)", Type: "aggregator", Countries: za,
			OriginCountries: za, DestinationCountries: za, Currencies: []string{"ZAR"},
			IntegrationStatus: IntegrationListed,
			Notes:             "The Courier Guy, Fastway, Internet Express and Pargo."},
		{Slug: "courier_guy", Name: "The Courier Guy", Type: "courier", Countries: za,
			OriginCountries: za, DestinationCountries: za, Currencies: []string{"ZAR"},
			IntegrationStatus: IntegrationListed, Notes: "Direct courier API."},
		{Slug: "pargo", Name: "Pargo", Type: "pudo", Countries: za,
			OriginCountries: za, DestinationCountries: za, Currencies: []string{"ZAR"},
			IntegrationStatus: IntegrationListed, Notes: "Click-and-collect pickup points."},
		{Slug: "shaq_express", Name: "ShaQ Express", Type: "courier", Countries: gh,
			OriginCountries: gh, DestinationCountries: gh, Currencies: []string{"GHS"},
			IntegrationStatus: IntegrationListed, Notes: "Nationwide courier with merchant API."},
		{Slug: "swoove", Name: "Swoove", Type: "aggregator", Countries: gh,
			OriginCountries: gh, DestinationCountries: gh, Currencies: []string{"GHS"},
			IntegrationStatus: IntegrationListed, Notes: "Bike and van courier aggregation."},
		{Slug: "pickup_mtaani", Name: "Pickup Mtaani", Type: "pudo", Countries: ke,
			OriginCountries: ke, DestinationCountries: ke, Currencies: []string{"KES"},
			IntegrationStatus: IntegrationListed, Notes: "Agent drop-off and pickup network."},
		{Slug: "glovo", Name: "Glovo On-Demand", Type: "on_demand", Countries: ke,
			OriginCountries: ke, DestinationCountries: ke, Currencies: []string{"KES"},
			IntegrationStatus: IntegrationListed, Notes: "Instant intra-city delivery."},
		{Slug: "wells_fargo", Name: "Wells Fargo Courier", Type: "courier", Countries: ke,
			OriginCountries: ke, DestinationCountries: ke, Currencies: []string{"KES"},
			IntegrationStatus: IntegrationListed, Notes: "Nationwide inter-county shipping."},
		{Slug: "dhl_express", Name: "DHL Express", Type: "international", Countries: panAfrican,
			OriginCountries: panAfrican, DestinationCountries: []string{"NG", "GH", "KE", "ZA"},
			Currencies:        []string{"NGN", "GHS", "KES", "ZAR"},
			IntegrationStatus: IntegrationListed, Notes: "Unified developer API; premium rates."},
		{Slug: "aramex", Name: "Aramex", Type: "international", Countries: panAfrican,
			OriginCountries: panAfrican, DestinationCountries: []string{"NG", "GH", "KE", "ZA"},
			Currencies:        []string{"NGN", "GHS", "KES", "ZAR"},
			IntegrationStatus: IntegrationListed, Notes: "Unified developer API; premium rates."},
	}
}

// ProviderAddress and ProviderCategory are setup options fetched from a live
// provider so merchants do not have to copy address codes by hand.
type ProviderAddress struct {
	ID          string `json:"id,omitempty"`
	AddressCode int    `json:"address_code"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	Phone       string `json:"phone"`
}

type ProviderParcel struct {
	ParcelID    string  `json:"parcel_id"`
	Description string  `json:"description"`
	WeightKG    float64 `json:"weight_kg"`
}

type ProviderCategory struct {
	CategoryID int    `json:"category_id"`
	Category   string `json:"category"`
}

type ProviderSetup struct {
	Addresses  []ProviderAddress  `json:"addresses"`
	Categories []ProviderCategory `json:"categories"`
	Parcels    []ProviderParcel   `json:"parcels,omitempty"`
	// ParcelMode says this carrier ships with saved parcel presets rather than
	// package categories, so the setup sheet keeps showing parcels even when the
	// parcels call failed and returned none.
	ParcelMode bool   `json:"parcel_mode,omitempty"`
	Warning    string `json:"warning,omitempty"`
	// WebhookURL is the callback the carrier account must send status updates
	// to. Shipbubble has no subscription API, so the merchant pastes this into
	// the carrier dashboard.
	WebhookURL string `json:"webhook_url,omitempty"`
}

func joinAddressParts(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, ", ")
}

// countryLabel turns an ISO code into the country name some carriers require in
// the address string.
func countryLabel(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "NG":
		return "Nigeria"
	case "GH":
		return "Ghana"
	case "KE":
		return "Kenya"
	case "ZA":
		return "South Africa"
	default:
		return strings.TrimSpace(code)
	}
}

func splitPersonName(name string) (string, string) {
	parts := strings.Fields(strings.TrimSpace(name))
	switch len(parts) {
	case 0:
		return "", ""
	case 1:
		return parts[0], ""
	default:
		return parts[0], strings.Join(parts[1:], " ")
	}
}

// addressUpdater is implemented by adapters that can edit an address they
// already hold, so a Biztika edit can reach the carrier's copy.
type addressUpdater interface {
	UpdateAddress(ctx context.Context, ref string, input AddressInput) error
}

// AddressInput is a merchant-entered pickup or delivery address. Latitude and
// longitude are optional but make validation much more accurate where the
// provider supports them.
type AddressInput struct {
	Name      string  `json:"name"`
	Phone     string  `json:"phone"`
	Email     string  `json:"email"`
	Address   string  `json:"address"`
	City      string  `json:"city"`
	State     string  `json:"state"`
	Country   string  `json:"country"`
	Zip       string  `json:"zip"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// addressCreator is implemented by adapters that can register a new address on
// the carrier account, so merchants never have to leave Biztika to add one.
type addressCreator interface {
	CreateAddress(ctx context.Context, input AddressInput) (ProviderAddress, error)
}

// setupDiscoverer is implemented by adapters that can list the account's saved
// addresses and package categories for the connect form.
type setupDiscoverer interface {
	Discover(ctx context.Context) (ProviderSetup, error)
}

func newProviderDiscoverer(slug string, config map[string]any) (setupDiscoverer, error) {
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case ProviderShipbubble:
		token := strings.TrimSpace(stringValue(config["api_token"]))
		if token == "" {
			return nil, fmt.Errorf("shipbubble API token is required to fetch setup options")
		}
		return &shipbubbleAdapter{
			cfg:    shipbubbleConfig{APIToken: token},
			client: &http.Client{Timeout: 20 * time.Second},
			base:   shipbubbleAPIBase,
		}, nil
	case ProviderTerminalAfrica:
		token := strings.TrimSpace(stringValue(config["api_token"]))
		if token == "" {
			return nil, fmt.Errorf("terminal africa API token is required to fetch setup options")
		}
		return &terminalAfricaAdapter{
			cfg: terminalAfricaConfig{
				APIToken: token,
				BaseURL:  strings.TrimSpace(stringValue(config["base_url"])),
			},
			client: &http.Client{Timeout: 20 * time.Second},
		}, nil
	default:
		return nil, fmt.Errorf("provider %q does not support setup discovery", slug)
	}
}

// quotePayload is what a quote id encodes. The id travels through the graph and
// the executions API, so booking can be completed without server-side quote
// storage while still verifying the business.
type quotePayload struct {
	BusinessID   string `json:"b"`
	Provider     string `json:"p"`
	RequestToken string `json:"t,omitempty"`
	ServiceCode  string `json:"s,omitempty"`
	CourierID    string `json:"c,omitempty"`
	RateID       string `json:"rt,omitempty"`
	RiderID      string `json:"r,omitempty"`
	RiderName    string `json:"rn,omitempty"`
	Partner      string `json:"n"`
	PriceMinor   int64  `json:"a"`
	Currency     string `json:"cur"`
	ETA          string `json:"e"`
}

func encodeQuote(payload quotePayload) string {
	raw, _ := json.Marshal(payload)
	return "q1_" + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeQuote(id string) (quotePayload, error) {
	var payload quotePayload
	if !strings.HasPrefix(id, "q1_") {
		return payload, fmt.Errorf("invalid delivery quote id")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "q1_"))
	if err != nil {
		return payload, fmt.Errorf("invalid delivery quote id")
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Provider == "" {
		return payload, fmt.Errorf("invalid delivery quote id")
	}
	return payload, nil
}

// newDeliveryAdapter builds an adapter for a connected provider. It returns an
// explicit error for providers that have no adapter, so the engine never falls
// back to fabricated quotes.
func newDeliveryAdapter(slug string, config map[string]any, db *gorm.DB) (deliveryAdapter, error) {
	switch strings.ToLower(strings.TrimSpace(slug)) {
	case ProviderShipbubble:
		cfg, err := parseShipbubbleConfig(config)
		if err != nil {
			return nil, err
		}
		return &shipbubbleAdapter{cfg: cfg, client: &http.Client{Timeout: 20 * time.Second}, base: shipbubbleAPIBase}, nil
	case ProviderBizUp:
		return &riderAdapter{db: db}, nil
	case ProviderTerminalAfrica:
		cfg, err := parseTerminalAfricaConfig(config)
		if err != nil {
			return nil, err
		}
		return &terminalAfricaAdapter{cfg: cfg, client: &http.Client{Timeout: 25 * time.Second}}, nil
	default:
		return nil, fmt.Errorf("no delivery adapter is available for provider %q", slug)
	}
}

// ─── Shipbubble ──────────────────────────────────────────────────────────────

type shipbubbleConfig struct {
	APIToken            string              `json:"api_token"`
	SenderAddressCode   int                 `json:"sender_address_code"`
	ReceiverAddressCode int                 `json:"receiver_address_code"`
	ZoneAddressCodes    map[string]int      `json:"receiver_address_codes"`
	CategoryID          int                 `json:"category_id"`
	PackageDimension    shipbubbleDimension `json:"package_dimension"`
	UnitWeightKG        float64             `json:"unit_weight_kg"`
	ServiceType         string              `json:"service_type"`
}

type shipbubbleDimension struct {
	Length float64 `json:"length"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func parseShipbubbleConfig(raw map[string]any) (shipbubbleConfig, error) {
	var cfg shipbubbleConfig
	if len(raw) == 0 {
		return cfg, fmt.Errorf("shipbubble credentials are missing")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return cfg, fmt.Errorf("invalid shipbubble credentials")
	}
	if err := json.Unmarshal(encoded, &cfg); err != nil {
		return cfg, fmt.Errorf("invalid shipbubble credentials")
	}
	cfg.APIToken = strings.TrimSpace(cfg.APIToken)
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// validate only checks the credential. Platform activation succeeds with the
// platform token alone; the booking fields are checked when a quote is asked
// for, so a merchant is never told a carrier is broken when it is just unset.
func (c shipbubbleConfig) validate() error {
	if c.APIToken == "" {
		return fmt.Errorf("shipbubble API token is required")
	}
	return nil
}

func (c *shipbubbleConfig) validateBooking() error {
	if c.SenderAddressCode <= 0 {
		return fmt.Errorf("shipbubble sender_address_code is required")
	}
	if c.ReceiverAddressCode <= 0 && len(c.ZoneAddressCodes) == 0 {
		return fmt.Errorf("shipbubble receiver_address_code or receiver_address_codes is required")
	}
	if c.CategoryID <= 0 {
		return fmt.Errorf("shipbubble category_id is required")
	}
	if c.PackageDimension.Length <= 0 {
		c.PackageDimension.Length = 20
	}
	if c.PackageDimension.Width <= 0 {
		c.PackageDimension.Width = 15
	}
	if c.PackageDimension.Height <= 0 {
		c.PackageDimension.Height = 10
	}
	if c.UnitWeightKG <= 0 {
		c.UnitWeightKG = 0.5
	}
	return nil
}

func (c shipbubbleConfig) receiverCode(zone string) (int, error) {
	for name, code := range c.ZoneAddressCodes {
		if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(zone)) && code > 0 {
			return code, nil
		}
	}
	if c.ReceiverAddressCode > 0 {
		return c.ReceiverAddressCode, nil
	}
	if strings.TrimSpace(zone) == "" {
		return 0, fmt.Errorf("shipbubble requires a delivery zone to resolve the receiver address")
	}
	return 0, fmt.Errorf("shipbubble has no receiver address code for zone %q", zone)
}

type shipbubbleAdapter struct {
	cfg    shipbubbleConfig
	client *http.Client
	base   string
}

func (a *shipbubbleAdapter) Slug() string { return ProviderShipbubble }

type shipbubbleEnvelope struct {
	Status  string          `json:"status"`
	Message string          `json:"message"`
	Errors  []string        `json:"errors"`
	Data    json.RawMessage `json:"data"`
}

func (a *shipbubbleAdapter) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode shipbubble request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.base, "/")+path, reader)
	if err != nil {
		return fmt.Errorf("build shipbubble request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.APIToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("shipbubble request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))

	var envelope shipbubbleEnvelope
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode == http.StatusUnauthorized {
		return apperrors.Invalid(fmt.Errorf("shipbubble rejected the API key (HTTP 401)"))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || strings.EqualFold(envelope.Status, "failed") {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		if len(envelope.Errors) > 0 {
			// Shipbubble puts the actionable reason ("Recipient valid email address
			// is required", …) in errors, not in message.
			message = strings.TrimSpace(message + ": " + strings.Join(envelope.Errors, "; "))
		}
		providerErr := fmt.Errorf("shipbubble: %s (HTTP %d)", message, resp.StatusCode)
		// A rejected address or key is the merchant's to fix, so it must not look
		// like the provider is down. Shipbubble reports a failed validation as
		// HTTP 200 with status "failed".
		if (resp.StatusCode >= 400 && resp.StatusCode < 500) || strings.EqualFold(envelope.Status, "failed") {
			return apperrors.Invalid(providerErr)
		}
		return providerErr
	}
	if out != nil {
		payload := envelope.Data
		if len(payload) == 0 || string(payload) == "null" {
			payload = raw
		}
		if err := json.Unmarshal(payload, out); err != nil {
			return fmt.Errorf("decode shipbubble response: %w", err)
		}
	}
	return nil
}

func (a *shipbubbleAdapter) Discover(ctx context.Context) (ProviderSetup, error) {
	var addresses struct {
		Results []struct {
			AddressCode int `json:"address_code"`
			AddressData struct {
				Name             string `json:"name"`
				FormattedAddress string `json:"formatted_address"`
				Phone            string `json:"phone"`
			} `json:"address_data"`
		} `json:"results"`
	}
	if err := a.do(ctx, http.MethodGet, "/shipping/address", nil, &addresses); err != nil {
		return ProviderSetup{}, err
	}
	var categories []struct {
		CategoryID int    `json:"category_id"`
		Category   string `json:"category"`
	}
	if err := a.do(ctx, http.MethodGet, "/shipping/labels/categories", nil, &categories); err != nil {
		return ProviderSetup{}, err
	}

	setup := ProviderSetup{
		Addresses:  make([]ProviderAddress, 0, len(addresses.Results)),
		Categories: make([]ProviderCategory, 0, len(categories)),
	}
	for _, row := range addresses.Results {
		if row.AddressCode <= 0 {
			continue
		}
		setup.Addresses = append(setup.Addresses, ProviderAddress{
			AddressCode: row.AddressCode,
			Name:        row.AddressData.Name,
			Address:     row.AddressData.FormattedAddress,
			Phone:       row.AddressData.Phone,
		})
	}
	for _, row := range categories {
		if row.CategoryID <= 0 || row.Category == "" {
			continue
		}
		setup.Categories = append(setup.Categories, ProviderCategory{CategoryID: row.CategoryID, Category: row.Category})
	}
	return setup, nil
}

// CreateAddress registers a pickup/delivery address on Shipbubble. Their API
// creates addresses through validation, which returns the address_code.
func (a *shipbubbleAdapter) CreateAddress(ctx context.Context, in AddressInput) (ProviderAddress, error) {
	// Shipbubble only validates an address string that carries the city, state
	// and country, so the form's parts are joined into one line.
	payload := map[string]any{
		"name":    in.Name,
		"email":   in.Email,
		"phone":   in.Phone,
		"address": joinAddressParts(in.Address, in.City, in.State, countryLabel(in.Country)),
	}

	// Coordinates take precedence over the address string in Shipbubble's
	// validator, so a point it cannot resolve would otherwise hide a perfectly
	// good typed address. Try the point first, then the text on its own.
	attempts := []map[string]any{payload}
	if in.Latitude != 0 && in.Longitude != 0 {
		withPoint := map[string]any{"latitude": in.Latitude, "longitude": in.Longitude}
		for key, value := range payload {
			withPoint[key] = value
		}
		attempts = []map[string]any{withPoint, payload}
	}

	var reason error
	for _, attempt := range attempts {
		// do() already unwraps the envelope's data, so this is the address itself.
		var out struct {
			AddressCode      int    `json:"address_code"`
			FormattedAddress string `json:"formatted_address"`
			Name             string `json:"name"`
			Phone            string `json:"phone"`
		}
		if err := a.do(ctx, http.MethodPost, "/shipping/address/validate", attempt, &out); err != nil {
			reason = err
			continue
		}
		if out.AddressCode <= 0 {
			reason = fmt.Errorf("we could not find a verified address there")
			continue
		}
		return ProviderAddress{
			AddressCode: out.AddressCode,
			Name:        defaultString(out.Name, in.Name),
			Address:     out.FormattedAddress,
			Phone:       defaultString(out.Phone, in.Phone),
		}, nil
	}
	if reason == nil {
		reason = fmt.Errorf("we could not find a verified address there")
	}
	// A rejected address is something the merchant can fix, so it must read as
	// their input being wrong, not as the carrier being down.
	return ProviderAddress{}, apperrors.Invalid(fmt.Errorf(
		"%v — add a street or landmark with the area, then the city and state", reason))
}

// UpdateAddress edits the contact details of a validated Shipbubble address.
// Shipbubble refuses to re-geocode an existing address, so the street it
// verified stays as it is.
func (a *shipbubbleAdapter) UpdateAddress(ctx context.Context, ref string, in AddressInput) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("shipbubble address id is missing")
	}
	payload := map[string]any{
		"name":  in.Name,
		"email": in.Email,
		"phone": in.Phone,
	}
	return a.do(ctx, http.MethodPatch, "/shipping/address/"+ref, payload, nil)
}

func (a *shipbubbleAdapter) Test(ctx context.Context) (string, error) {
	var out struct {
		Balance  float64 `json:"balance"`
		Currency string  `json:"currency"`
	}
	if err := a.do(ctx, http.MethodGet, "/shipping/wallet/balance", nil, &out); err != nil {
		return "", err
	}
	return fmt.Sprintf("Shipbubble connected. Wallet balance: %.2f %s.", out.Balance, defaultString(out.Currency, "NGN")), nil
}

type shipbubbleItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	UnitWeight  string `json:"unit_weight"`
	UnitAmount  string `json:"unit_amount"`
	Quantity    string `json:"quantity"`
}

type shipbubbleRateRequest struct {
	SenderAddressCode   int                 `json:"sender_address_code"`
	ReceiverAddressCode int                 `json:"reciever_address_code"`
	PickupDate          string              `json:"pickup_date"`
	CategoryID          int                 `json:"category_id"`
	PackageItems        []shipbubbleItem    `json:"package_items"`
	PackageDimension    shipbubbleDimension `json:"package_dimension"`
	ServiceType         string              `json:"service_type,omitempty"`
}

type shipbubbleCourier struct {
	CourierID   json.RawMessage `json:"courier_id"`
	CourierName string          `json:"courier_name"`
	ServiceCode string          `json:"service_code"`
	DeliveryETA string          `json:"delivery_eta"`
	Currency    string          `json:"currency"`
	Total       float64         `json:"total"`
}

func (a *shipbubbleAdapter) Quote(ctx context.Context, businessID uuid.UUID, req DeliveryQuoteRequest) ([]Quote, error) {
	if err := a.cfg.validateBooking(); err != nil {
		return nil, err
	}
	receiver, err := a.cfg.receiverCode(req.Zone)
	if err != nil {
		return nil, err
	}
	amount := strconv.FormatFloat(float64(req.OrderTotalMinor)/100, 'f', 2, 64)
	payload := shipbubbleRateRequest{
		SenderAddressCode:   a.cfg.SenderAddressCode,
		ReceiverAddressCode: receiver,
		PickupDate:          time.Now().Add(24 * time.Hour).Format("2006-01-02"),
		CategoryID:          a.cfg.CategoryID,
		PackageItems: []shipbubbleItem{{
			Name:        "Order",
			Description: "Order delivery",
			UnitWeight:  strconv.FormatFloat(a.cfg.UnitWeightKG, 'f', 3, 64),
			UnitAmount:  amount,
			Quantity:    "1",
		}},
		PackageDimension: a.cfg.PackageDimension,
		ServiceType:      a.cfg.ServiceType,
	}
	var out struct {
		RequestToken string              `json:"request_token"`
		Couriers     []shipbubbleCourier `json:"couriers"`
	}
	if err := a.do(ctx, http.MethodPost, "/shipping/fetch_rates", payload, &out); err != nil {
		return nil, err
	}
	if out.RequestToken == "" {
		return nil, fmt.Errorf("shipbubble did not return a rate request token")
	}
	quotes := make([]Quote, 0, len(out.Couriers))
	for _, c := range out.Couriers {
		courierID := strings.Trim(strings.TrimSpace(string(c.CourierID)), `"`)
		if c.ServiceCode == "" || courierID == "" {
			continue
		}
		quotes = append(quotes, Quote{
			ID: encodeQuote(quotePayload{
				BusinessID:   businessID.String(),
				Provider:     ProviderShipbubble,
				RequestToken: out.RequestToken,
				ServiceCode:  c.ServiceCode,
				CourierID:    courierID,
				Partner:      defaultString(c.CourierName, c.ServiceCode),
				PriceMinor:   int64(math.Round(c.Total * 100)),
				Currency:     defaultString(c.Currency, "NGN"),
				ETA:          c.DeliveryETA,
			}),
			Provider:         ProviderShipbubble,
			Partner:          defaultString(c.CourierName, c.ServiceCode),
			PriceMinor:       int64(math.Round(c.Total * 100)),
			Currency:         defaultString(c.Currency, "NGN"),
			ETA:              c.DeliveryETA,
			RequiresApproval: true,
		})
	}
	if len(quotes) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("shipbubble returned no courier rates for this delivery"))
	}
	sort.SliceStable(quotes, func(i, j int) bool { return quotes[i].PriceMinor < quotes[j].PriceMinor })
	return quotes, nil
}

func (a *shipbubbleAdapter) Book(ctx context.Context, businessID uuid.UUID, quote quotePayload) (map[string]any, error) {
	if quote.RequestToken == "" || quote.ServiceCode == "" || quote.CourierID == "" {
		return nil, fmt.Errorf("the selected shipbubble quote is incomplete; request a fresh quote")
	}
	payload := map[string]any{
		"request_token": quote.RequestToken,
		"service_code":  quote.ServiceCode,
		"courier_id":    quote.CourierID,
	}
	var out struct {
		OrderID     string `json:"order_id"`
		Status      string `json:"status"`
		TrackingURL string `json:"tracking_url"`
		Courier     struct {
			Name string `json:"name"`
		} `json:"courier"`
		Payment struct {
			ShippingFee float64 `json:"shipping_fee"`
			Currency    string  `json:"currency"`
			Status      string  `json:"status"`
		} `json:"payment"`
	}
	if err := a.do(ctx, http.MethodPost, "/shipping/labels", payload, &out); err != nil {
		return nil, err
	}
	if out.OrderID == "" {
		return nil, fmt.Errorf("shipbubble did not return a shipment id")
	}
	return map[string]any{
		"simulated":          false,
		"provider":           ProviderShipbubble,
		"provider_order_id":  out.OrderID,
		"status":             defaultString(out.Status, "pending"),
		"courier":            out.Courier.Name,
		"tracking_url":       out.TrackingURL,
		"shipping_fee_minor": int64(math.Round(out.Payment.ShippingFee * 100)),
		"currency":           defaultString(out.Payment.Currency, quote.Currency),
	}, nil
}

// ─── Terminal Africa ─────────────────────────────────────────────────────────

// shipmentTracker is optional: adapters that expose live tracking implement it.
type shipmentTracker interface {
	Track(ctx context.Context, shipmentID string) (map[string]any, error)
}

type terminalAfricaConfig struct {
	APIToken        string            `json:"api_token"`
	BaseURL         string            `json:"base_url"`
	PickupAddress   string            `json:"pickup_address"`
	DeliveryAddress string            `json:"delivery_address"`
	ZoneAddresses   map[string]string `json:"delivery_addresses"`
	ParcelID        string            `json:"parcel_id"`
	PickupOption    string            `json:"pickup_option"`
	Currency        string            `json:"currency"`
}

func parseTerminalAfricaConfig(raw map[string]any) (terminalAfricaConfig, error) {
	var cfg terminalAfricaConfig
	if len(raw) == 0 {
		return cfg, fmt.Errorf("terminal africa credentials are missing")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return cfg, fmt.Errorf("invalid terminal africa credentials")
	}
	if err := json.Unmarshal(encoded, &cfg); err != nil {
		return cfg, fmt.Errorf("invalid terminal africa credentials")
	}
	cfg.APIToken = strings.TrimSpace(cfg.APIToken)
	cfg.PickupAddress = strings.TrimSpace(cfg.PickupAddress)
	cfg.DeliveryAddress = strings.TrimSpace(cfg.DeliveryAddress)
	cfg.ParcelID = strings.TrimSpace(cfg.ParcelID)
	cfg.PickupOption = strings.ToLower(strings.TrimSpace(cfg.PickupOption))
	cfg.Currency = strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// validate only checks the credential so platform activation can verify the
// account before the merchant has supplied pickup/delivery addresses.
func (c *terminalAfricaConfig) validate() error {
	if c.APIToken == "" {
		return fmt.Errorf("terminal africa API token is required")
	}
	return nil
}

func (c *terminalAfricaConfig) validateBooking() error {
	if c.PickupAddress == "" {
		return fmt.Errorf("terminal africa pickup_address is required")
	}
	if c.DeliveryAddress == "" && len(c.ZoneAddresses) == 0 {
		return fmt.Errorf("terminal africa delivery_address or delivery_addresses is required")
	}
	if c.ParcelID == "" {
		return fmt.Errorf("terminal africa parcel_id is required")
	}
	if c.PickupOption == "" {
		c.PickupOption = "pickup"
	}
	switch c.PickupOption {
	case "pickup", "priority_pickup", "scheduled_pickup", "dropoff":
	default:
		return fmt.Errorf("terminal africa pickup_option must be pickup, priority_pickup, scheduled_pickup or dropoff")
	}
	if c.Currency == "" {
		c.Currency = "NGN"
	}
	return nil
}

func (c terminalAfricaConfig) deliveryAddress(zone string) (string, error) {
	for name, address := range c.ZoneAddresses {
		if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(zone)) && strings.TrimSpace(address) != "" {
			return strings.TrimSpace(address), nil
		}
	}
	if c.DeliveryAddress != "" {
		return c.DeliveryAddress, nil
	}
	if strings.TrimSpace(zone) == "" {
		return "", fmt.Errorf("terminal africa requires a delivery zone to resolve the receiver address")
	}
	return "", fmt.Errorf("terminal africa has no delivery address for zone %q", zone)
}

func (c terminalAfricaConfig) baseURL() string {
	if base := strings.TrimSpace(c.BaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	return terminalAfricaBaseURL
}

type terminalAfricaAdapter struct {
	cfg    terminalAfricaConfig
	client *http.Client
}

func (a *terminalAfricaAdapter) Slug() string { return ProviderTerminalAfrica }

type terminalAfricaEnvelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// terminalAfricaCarrier accepts the two shapes the API uses for `carrier`: a
// bare carrier reference string on shipments and an object elsewhere.
type terminalAfricaCarrier struct {
	Name string
}

func (c *terminalAfricaCarrier) UnmarshalJSON(raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var reference string
		if err := json.Unmarshal(raw, &reference); err != nil {
			return err
		}
		c.Name = strings.TrimSpace(reference)
		return nil
	}
	var object struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	c.Name = strings.TrimSpace(object.Name)
	return nil
}

func (a *terminalAfricaAdapter) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode terminal africa request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.cfg.baseURL()+path, reader)
	if err != nil {
		return fmt.Errorf("build terminal africa request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.APIToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("terminal africa request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var envelope terminalAfricaEnvelope
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode == http.StatusUnauthorized {
		// A key that is missing KYC or belongs to the other environment is a
		// credential problem, not an outage — say so instead of a bare 503.
		return apperrors.Invalid(fmt.Errorf("terminal africa rejected the API key (HTTP 401) — check that the key matches the environment (live vs sandbox) and that its account completed KYC"))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (len(envelope.Data) > 0 && !envelope.Status) {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		err := fmt.Errorf("terminal africa: %s (HTTP %d)", message, resp.StatusCode)
		// Provider rejections (expired/used rate, bad address, ...) are caller
		// errors; surface them as 4xx instead of an opaque internal error.
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return apperrors.Invalid(err)
		}
		return err
	}
	if out != nil {
		payload := envelope.Data
		if len(payload) == 0 || string(payload) == "null" {
			payload = raw
		}
		if err := json.Unmarshal(payload, out); err != nil {
			return fmt.Errorf("decode terminal africa response: %w", err)
		}
	}
	return nil
}

// CreateWebhook registers a callback URL on the Terminal Africa account. It is
// the only one of the two carriers with a subscription API; Shipbubble's URL is
// configured in its dashboard.
func (a *terminalAfricaAdapter) CreateWebhook(ctx context.Context, webhookURL string, live bool, events []string) (string, error) {
	if err := a.cfg.validateBooking(); err != nil {
		return "", err
	}
	webhookURL = strings.TrimSpace(webhookURL)
	if webhookURL == "" {
		return "", fmt.Errorf("a webhook url is required")
	}
	if len(events) == 0 {
		return "", fmt.Errorf("at least one webhook event is required")
	}
	payload := map[string]any{
		"name":   "Biztika shipment updates",
		"active": true,
		"events": events,
		"live":   live,
		"url":    webhookURL,
	}
	var out struct {
		WebhookID string `json:"webhook_id"`
	}
	if err := a.do(ctx, http.MethodPost, "/webhooks", payload, &out); err != nil {
		return "", err
	}
	return out.WebhookID, nil
}

func (a *terminalAfricaAdapter) Discover(ctx context.Context) (ProviderSetup, error) {
	var addresses struct {
		Addresses []struct {
			AddressID string `json:"address_id"`
			Name      string `json:"name"`
			FirstName string `json:"first_name"`
			LastName  string `json:"last_name"`
			Line1     string `json:"line1"`
			City      string `json:"city"`
			State     string `json:"state"`
			Country   string `json:"country"`
			Phone     string `json:"phone"`
		} `json:"addresses"`
	}
	var parcels struct {
		Parcels []struct {
			ParcelID    string  `json:"parcel_id"`
			Description string  `json:"description"`
			TotalWeight float64 `json:"total_weight"`
			Weight      float64 `json:"weight"`
			WeightUnit  string  `json:"weight_unit"`
		} `json:"parcels"`
	}

	// Fetch both lists together. Terminal Africa can take a long time on the
	// parcels list; a slow parcels call must not hide the pickup addresses the
	// merchant can already use.
	discoveryCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var addressesErr, parcelsErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		addressesErr = a.do(discoveryCtx, http.MethodGet, "/addresses?perPage=100", nil, &addresses)
	}()
	go func() {
		defer wg.Done()
		parcelsErr = a.do(discoveryCtx, http.MethodGet, "/parcels?perPage=100", nil, &parcels)
	}()
	wg.Wait()
	if addressesErr != nil {
		return ProviderSetup{}, addressesErr
	}

	setup := ProviderSetup{
		Addresses:  make([]ProviderAddress, 0, len(addresses.Addresses)),
		Parcels:    make([]ProviderParcel, 0, len(parcels.Parcels)),
		ParcelMode: true,
	}
	if parcelsErr != nil {
		if errors.Is(parcelsErr, context.DeadlineExceeded) {
			setup.Warning = "Terminal Africa did not return its saved parcel presets in time. Refresh the parcel list to try again."
		} else {
			setup.Warning = fmt.Sprintf("Terminal Africa did not return its saved parcel presets (%v). Refresh the parcel list to try again.", parcelsErr)
		}
	}
	for _, row := range addresses.Addresses {
		if strings.TrimSpace(row.AddressID) == "" {
			continue
		}
		name := strings.TrimSpace(row.Name)
		if name == "" {
			name = strings.TrimSpace(row.FirstName + " " + row.LastName)
		}
		location := strings.TrimSpace(strings.Join([]string{row.Line1, row.City, row.State, row.Country}, ", "))
		setup.Addresses = append(setup.Addresses, ProviderAddress{
			ID:      row.AddressID,
			Name:    name,
			Address: location,
			Phone:   row.Phone,
		})
	}
	for _, row := range parcels.Parcels {
		if strings.TrimSpace(row.ParcelID) == "" {
			continue
		}
		weight := row.TotalWeight
		if weight <= 0 {
			weight = row.Weight
		}
		setup.Parcels = append(setup.Parcels, ProviderParcel{
			ParcelID:    row.ParcelID,
			Description: row.Description,
			WeightKG:    weight,
		})
	}
	return setup, nil
}

// CreateAddress registers an address on Terminal Africa. City and state are
// required by them; the rest is passed through when present.
func (a *terminalAfricaAdapter) CreateAddress(ctx context.Context, in AddressInput) (ProviderAddress, error) {
	first, last := splitPersonName(in.Name)
	payload := map[string]any{
		"name":           in.Name,
		"first_name":     first,
		"last_name":      last,
		"phone":          in.Phone,
		"line1":          in.Address,
		"city":           in.City,
		"state":          in.State,
		"country":        strings.ToUpper(in.Country),
		"is_residential": true,
	}
	if in.Email != "" {
		payload["email"] = in.Email
	}
	if in.Zip != "" {
		payload["zip"] = in.Zip
	}
	if in.Latitude != 0 && in.Longitude != 0 {
		payload["coordinates"] = map[string]any{"lat": in.Latitude, "lng": in.Longitude}
	}
	var out struct {
		AddressID string `json:"address_id"`
		Name      string `json:"name"`
		Line1     string `json:"line1"`
		City      string `json:"city"`
		State     string `json:"state"`
		Phone     string `json:"phone"`
	}
	if err := a.do(ctx, http.MethodPost, "/addresses", payload, &out); err != nil {
		return ProviderAddress{}, err
	}
	if strings.TrimSpace(out.AddressID) == "" {
		return ProviderAddress{}, fmt.Errorf("terminal africa did not return an address id")
	}
	formatted := strings.TrimSpace(strings.Join([]string{out.Line1, out.City, out.State}, ", "))
	return ProviderAddress{
		ID:      out.AddressID,
		Name:    defaultString(out.Name, in.Name),
		Address: formatted,
		Phone:   defaultString(out.Phone, in.Phone),
	}, nil
}

// UpdateAddress rewrites a Terminal Africa address in place.
func (a *terminalAfricaAdapter) UpdateAddress(ctx context.Context, ref string, in AddressInput) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("terminal africa address id is missing")
	}
	first, last := splitPersonName(in.Name)
	payload := map[string]any{
		"first_name":     first,
		"last_name":      last,
		"line1":          in.Address,
		"city":           in.City,
		"state":          in.State,
		"country":        strings.ToUpper(in.Country),
		"is_residential": true,
	}
	if in.Phone != "" {
		payload["phone"] = in.Phone
	}
	if in.Email != "" {
		payload["email"] = in.Email
	}
	if in.Zip != "" {
		payload["zip"] = in.Zip
	}
	return a.do(ctx, http.MethodPut, "/addresses/"+ref, payload, nil)
}

func (a *terminalAfricaAdapter) Test(ctx context.Context) (string, error) {
	var out struct {
		Pagination struct {
			Total int `json:"total"`
		} `json:"pagination"`
	}
	if err := a.do(ctx, http.MethodGet, "/addresses?perPage=1", nil, &out); err != nil {
		return "", err
	}
	return fmt.Sprintf("Terminal Africa connected. %d saved pickup/delivery address(es) available.", out.Pagination.Total), nil
}

func (a *terminalAfricaAdapter) Quote(ctx context.Context, businessID uuid.UUID, req DeliveryQuoteRequest) ([]Quote, error) {
	if err := a.cfg.validateBooking(); err != nil {
		return nil, err
	}
	delivery, err := a.cfg.deliveryAddress(req.Zone)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("pickup_address", a.cfg.PickupAddress)
	query.Set("delivery_address", delivery)
	query.Set("parcel_id", a.cfg.ParcelID)
	query.Set("currency", a.cfg.Currency)

	var out []struct {
		Amount                 *float64 `json:"amount"`
		CarrierID              string   `json:"carrier_id"`
		CarrierName            string   `json:"carrier_name"`
		CarrierRateDescription string   `json:"carrier_rate_description"`
		Currency               string   `json:"currency"`
		DeliveryTime           string   `json:"delivery_time"`
		RateID                 string   `json:"rate_id"`
		PickupTime             string   `json:"pickup_time"`
	}
	if err := a.do(ctx, http.MethodGet, "/rates/shipment?"+query.Encode(), nil, &out); err != nil {
		return nil, err
	}

	quotes := make([]Quote, 0, len(out))
	for _, row := range out {
		if row.RateID == "" || row.Amount == nil || *row.Amount <= 0 {
			continue
		}
		partner := defaultString(row.CarrierName, row.CarrierRateDescription)
		eta := row.DeliveryTime
		if eta == "" {
			eta = row.PickupTime
		}
		priceMinor := int64(math.Round(*row.Amount * 100))
		quotes = append(quotes, Quote{
			ID: encodeQuote(quotePayload{
				BusinessID: businessID.String(),
				Provider:   ProviderTerminalAfrica,
				RateID:     row.RateID,
				CourierID:  row.CarrierID,
				Partner:    partner,
				PriceMinor: priceMinor,
				Currency:   defaultString(row.Currency, a.cfg.Currency),
				ETA:        eta,
			}),
			Provider:         ProviderTerminalAfrica,
			Partner:          partner,
			PriceMinor:       priceMinor,
			Currency:         defaultString(row.Currency, a.cfg.Currency),
			ETA:              eta,
			RequiresApproval: true,
		})
	}
	if len(quotes) == 0 {
		return nil, fmt.Errorf("terminal africa returned no carrier rates for this delivery")
	}
	sort.SliceStable(quotes, func(i, j int) bool { return quotes[i].PriceMinor < quotes[j].PriceMinor })
	return quotes, nil
}

func (a *terminalAfricaAdapter) Book(ctx context.Context, businessID uuid.UUID, quote quotePayload) (map[string]any, error) {
	if err := a.cfg.validateBooking(); err != nil {
		return nil, err
	}
	if quote.RateID == "" {
		return nil, fmt.Errorf("the selected terminal africa quote is incomplete; request a fresh quote")
	}
	payload := map[string]any{
		"rate_id":       quote.RateID,
		"pickup_option": a.cfg.PickupOption,
	}
	var out struct {
		ShipmentID           string                `json:"shipment_id"`
		Status               string                `json:"status"`
		ShipmentCost         float64               `json:"shipment_cost"`
		ShipmentCostCurrency string                `json:"shipment_cost_currency"`
		Carrier              terminalAfricaCarrier `json:"carrier"`
		Extras               struct {
			TrackingNumber string `json:"tracking_number"`
			TrackingURL    string `json:"tracking_url"`
		} `json:"extras"`
		Metadata struct {
			SelectedRate struct {
				Amount      float64 `json:"amount"`
				Currency    string  `json:"currency"`
				CarrierName string  `json:"carrier_name"`
			} `json:"selected_rate"`
		} `json:"metadata"`
	}
	if err := a.do(ctx, http.MethodPost, "/shipments/pickup", payload, &out); err != nil {
		return nil, err
	}
	if out.ShipmentID == "" {
		return nil, fmt.Errorf("terminal africa did not return a shipment id")
	}
	// The shipment response carries no top-level shipment_cost; the charged
	// amount of the booked rate is echoed in metadata.selected_rate.
	feeMinor := int64(math.Round(out.ShipmentCost * 100))
	if feeMinor <= 0 {
		feeMinor = int64(math.Round(out.Metadata.SelectedRate.Amount * 100))
	}
	if feeMinor <= 0 {
		feeMinor = quote.PriceMinor
	}
	courier := defaultString(out.Metadata.SelectedRate.CarrierName, out.Carrier.Name)
	return map[string]any{
		"simulated":          false,
		"provider":           ProviderTerminalAfrica,
		"provider_order_id":  out.ShipmentID,
		"status":             defaultString(out.Status, "confirmed"),
		"courier":            defaultString(courier, quote.Partner),
		"tracking_number":    out.Extras.TrackingNumber,
		"tracking_url":       out.Extras.TrackingURL,
		"shipping_fee_minor": feeMinor,
		"currency":           defaultString(out.ShipmentCostCurrency, defaultString(out.Metadata.SelectedRate.Currency, quote.Currency)),
	}, nil
}

func (a *terminalAfricaAdapter) Track(ctx context.Context, shipmentID string) (map[string]any, error) {
	shipmentID = strings.TrimSpace(shipmentID)
	if shipmentID == "" {
		return nil, fmt.Errorf("shipment id is required")
	}
	var out struct {
		ShipmentID            string           `json:"shipment_id"`
		Status                string           `json:"status"`
		CarrierTrackingNumber string           `json:"carrier_tracking_number"`
		TrackingStatus        map[string]any   `json:"tracking_status"`
		Events                []map[string]any `json:"events"`
	}
	if err := a.do(ctx, http.MethodGet, "/shipments/track/"+url.PathEscape(shipmentID), nil, &out); err != nil {
		return nil, err
	}
	return map[string]any{
		"provider":          ProviderTerminalAfrica,
		"provider_order_id": defaultString(out.ShipmentID, shipmentID),
		"status":            out.Status,
		"tracking_number":   out.CarrierTrackingNumber,
		"tracking_status":   out.TrackingStatus,
		"events":            out.Events,
	}, nil
}

// ─── Biztika riders ────────────────────────────────────────────────────────────

type riderAdapter struct {
	db *gorm.DB
}

func (a *riderAdapter) Slug() string { return ProviderBizUp }

func (a *riderAdapter) Test(context.Context) (string, error) {
	return "Biztika riders are managed in this business's rider list.", nil
}

func (a *riderAdapter) Quote(ctx context.Context, businessID uuid.UUID, req DeliveryQuoteRequest) ([]Quote, error) {
	var riders []Rider
	if err := a.db.WithContext(ctx).
		Where("business_id = ? AND is_active = true AND is_available = true", businessID).
		Order("fee_minor ASC, created_at ASC").Find(&riders).Error; err != nil {
		return nil, fmt.Errorf("load riders: %w", err)
	}
	var match *Rider
	for i := range riders {
		decodeRider(&riders[i])
		if req.Zone == "" || riderServesZone(&riders[i], req.Zone) {
			match = &riders[i]
			break
		}
	}
	if match == nil {
		return nil, fmt.Errorf("no available rider serves zone %q", req.Zone)
	}
	return []Quote{{
		ID: encodeQuote(quotePayload{
			BusinessID: businessID.String(),
			Provider:   ProviderBizUp,
			RiderID:    match.ID.String(),
			RiderName:  match.Name,
			Partner:    match.Name,
			PriceMinor: match.FeeMinor,
			Currency:   "NGN",
			ETA:        "1-2 hours",
		}),
		Provider:         ProviderBizUp,
		Partner:          match.Name,
		PriceMinor:       match.FeeMinor,
		Currency:         "NGN",
		ETA:              "1-2 hours",
		RequiresApproval: false,
	}}, nil
}

func (a *riderAdapter) Book(ctx context.Context, businessID uuid.UUID, quote quotePayload) (map[string]any, error) {
	if quote.RiderID == "" {
		return nil, fmt.Errorf("the selected rider quote is incomplete; request a fresh quote")
	}
	id, err := uuid.Parse(quote.RiderID)
	if err != nil {
		return nil, fmt.Errorf("invalid rider quote")
	}
	var rider Rider
	if err := a.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", id, businessID).First(&rider).Error; err != nil {
		return nil, fmt.Errorf("assigned rider was not found")
	}
	return map[string]any{
		"simulated": false,
		"provider":  ProviderBizUp,
		"rider_id":  rider.ID.String(),
		"courier":   rider.Name,
		"status":    "assigned",
	}, nil
}

func riderServesZone(rider *Rider, zone string) bool {
	for _, name := range rider.ZoneNameList {
		if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(zone)) {
			return true
		}
	}
	for _, id := range rider.ZoneIDList {
		if strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(zone)) {
			return true
		}
	}
	return false
}
