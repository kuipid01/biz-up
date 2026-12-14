package deliveryhub

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/crypto"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Defaults let a store go live without typing a single price.
const (
	DefaultFlatFeeMinor     int64 = 150000  // ₦1,500
	DefaultPerKMBaseMinor   int64 = 80000   // ₦800
	DefaultPerKMRateMinor   int64 = 15000   // ₦150 per km
	DefaultPerKMMinFeeMinor int64 = 100000  // ₦1,000
	defaultPreviewSubtotal  int64 = 2000000 // ₦20,000
)

type Service struct {
	repo      *Repository
	encryptor crypto.Encryptor
}

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

// SetEncryptor enables encrypted provider credentials. Without it, connecting
// a company is refused instead of writing a secret in plain text.
func (s *Service) SetEncryptor(encryptor crypto.Encryptor) { s.encryptor = encryptor }

func DefaultFlatConfig() FlatConfig {
	return FlatConfig{FeeMinor: DefaultFlatFeeMinor}
}

func DefaultPerKMConfig() PerKMConfig {
	return PerKMConfig{
		BaseFeeMinor:   DefaultPerKMBaseMinor,
		RatePerKMMinor: DefaultPerKMRateMinor,
		MinFeeMinor:    DefaultPerKMMinFeeMinor,
	}
}

// GetHub loads the setup, filling in defaults for a store that has never
// opened the page.
func (s *Service) GetHub(ctx context.Context, businessID uuid.UUID) (*HubView, error) {
	settings, err := s.repo.EnsureSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	name, currency, err := s.repo.BusinessNameAndCurrency(ctx, businessID)
	if err != nil {
		return nil, err
	}
	configs, err := s.repo.MethodConfigs(ctx, businessID)
	if err != nil {
		return nil, err
	}
	zones, err := s.repo.Zones(ctx, businessID)
	if err != nil {
		return nil, err
	}
	hub := s.hubFromSettings(settings, name, currency, configs, zones)
	links, err := s.repo.ListProviderLinks(ctx, businessID)
	if err != nil {
		return nil, err
	}
	hub.Providers = providerViews(links)
	return hub, nil
}

func providerViews(links []ProviderLink) []ProviderView {
	out := make([]ProviderView, 0, len(links))
	for _, link := range links {
		var results []string
		_ = json.Unmarshal(link.RecentResults, &results)
		view := ProviderView{
			Provider:     link.Provider,
			DisplayName:  ProviderDisplayName(link.Provider),
			Enabled:      link.Enabled,
			MarkupType:   link.MarkupType,
			MarkupValue:  link.MarkupValue,
			Priority:     link.Priority,
			Health:       ProviderHealth(results),
			LastError:    link.LastError,
			LastTestedAt: link.LastTestedAt,
			Connected:    strings.TrimSpace(link.Credentials) != "",
		}
		out = append(out, view)
	}
	return out
}

// ProviderDisplayName falls back to the slug for an unregistered company.
func ProviderDisplayName(slug string) string {
	if adapter := ProviderBySlug(slug); adapter != nil {
		return adapter.DisplayName()
	}
	return slug
}

func (s *Service) hubFromSettings(settings *Settings, businessName, currency string, configs map[Method]models.JSONB, zones []Zone) *HubView {
	flat := DefaultFlatConfig()
	if raw, ok := configs[MethodFlat]; ok && len(raw) > 0 {
		var decoded FlatConfig
		if json.Unmarshal(raw, &decoded) == nil {
			flat = decoded
		}
	}
	perKM := DefaultPerKMConfig()
	if raw, ok := configs[MethodPerKM]; ok && len(raw) > 0 {
		var decoded PerKMConfig
		if json.Unmarshal(raw, &decoded) == nil {
			perKM = decoded
		}
	}

	view := &HubView{
		Status:         settings.Status,
		Mode:           settings.Mode,
		ActiveMethod:   settings.ActiveMethod,
		FallbackMethod: settings.FallbackMethod,
		RoadFactor:     settings.RoadFactor,
		Limits: LimitsView{
			MaxDistanceKM:  settings.MaxDistanceKM,
			MaxFeeMinor:    settings.MaxFeeMinor,
			FreeOverMinor:  settings.FreeOverMinor,
			MinOrderMinor:  settings.MinOrderMinor,
			RoundToMinor:   settings.RoundToMinor,
			NearMissKM:     settings.NearMissKM,
			AssignmentRule: settings.AssignmentRule,
		},
		Flat:         flat,
		PerKM:        perKM,
		Zones:        zoneViews(zones),
		Currency:     strings.ToUpper(strings.TrimSpace(currency)),
		BusinessName: businessName,
		Hours:        settings.Hours,
		UpdatedAt:    settings.UpdatedAt,
	}
	if view.Currency == "" {
		view.Currency = "NGN"
	}
	if settings.OriginLat != nil && settings.OriginLng != nil {
		view.Origin = &OriginView{
			Lat:     *settings.OriginLat,
			Lng:     *settings.OriginLng,
			Address: settings.OriginAddress,
			Phone:   settings.OriginPhone,
		}
	}

	view.Checklist = checklist(view)
	view.State = state(view)
	view.Summary = summary(view)
	view.Warnings = warnings(view)
	return view
}

func checklist(hub *HubView) []ChecklistItem {
	items := []ChecklistItem{
		{Key: "mode", Label: "Choose how you deliver", Step: 0, Done: hub.Mode != ""},
	}
	locationRequired := hub.Mode != ModePickupOnly && hub.ActiveMethod != MethodFlat
	items = append(items,
		ChecklistItem{
			Key:   "location",
			Label: "Add your store location",
			Step:  1,
			Done:  !locationRequired || hub.Origin != nil,
		},
		ChecklistItem{
			Key:   "prices",
			Label: "Set your delivery prices",
			Step:  3,
			Done: hub.Mode == ModePickupOnly ||
				(hub.ActiveMethod == MethodFlat && hub.Flat.FeeMinor >= 0) ||
				(hub.ActiveMethod == MethodZones && len(hub.Zones) > 0) ||
				(hub.ActiveMethod == MethodPerKM && (hub.PerKM.RatePerKMMinor > 0 || hub.PerKM.BaseFeeMinor > 0)),
		},
		ChecklistItem{Key: "limits", Label: "Review your safety limits", Step: 4, Done: true},
	)
	return items
}

func state(hub *HubView) string {
	if hub.Status == StatusLive && hub.Origin == nil && hub.Mode != ModePickupOnly && hub.ActiveMethod != MethodFlat {
		return "needs_attention"
	}
	if hub.Status == "" {
		return string(StatusNotSetUp)
	}
	return string(hub.Status)
}

func summary(hub *HubView) string {
	currency := hub.Currency
	if hub.Mode == ModePickupOnly {
		return "Customers collect their orders from your store. Delivery is off."
	}
	var b strings.Builder
	switch hub.ActiveMethod {
	case MethodFlat:
		if hub.Flat.FeeMinor == 0 {
			b.WriteString("Delivery is free for every order.")
		} else {
			fmt.Fprintf(&b, "Delivery costs %s.", FormatMoney(hub.Flat.FeeMinor, currency))
		}
	case MethodZones:
		if len(hub.Zones) == 0 {
			b.WriteString("Zone prices are not set up yet.")
			break
		}
		parts := make([]string, 0, len(hub.Zones))
		for _, zone := range hub.Zones {
			parts = append(parts, fmt.Sprintf("%s–%s %s",
				formatKMPlain(zone.FromKM), formatKMPlain(zone.ToKM),
				FormatMoney(zone.FeeMinor, currency)))
		}
		fmt.Fprintf(&b, "Customers pay by distance band: %s.", strings.Join(parts, ", "))
	case MethodPerKM:
		limit := hub.Limits.MaxDistanceKM
		if limit > 0 {
			fmt.Fprintf(&b, "Customers within %.1f km can order. ", limit)
		}
		fmt.Fprintf(&b, "They pay %s plus %s per km", FormatMoney(hub.PerKM.BaseFeeMinor, currency), FormatMoney(hub.PerKM.RatePerKMMinor, currency))
		if hub.PerKM.MinFeeMinor > 0 {
			fmt.Fprintf(&b, ", minimum %s", FormatMoney(hub.PerKM.MinFeeMinor, currency))
		}
		if hub.Limits.MaxFeeMinor > 0 {
			fmt.Fprintf(&b, ", up to %s", FormatMoney(hub.Limits.MaxFeeMinor, currency))
		}
		b.WriteString(".")
	default:
		b.WriteString("Delivery pricing is not set up yet.")
	}
	if hub.Limits.FreeOverMinor > 0 {
		fmt.Fprintf(&b, " Free over %s.", FormatMoney(hub.Limits.FreeOverMinor, currency))
	}
	return strings.TrimSpace(b.String())
}

func warnings(hub *HubView) []string {
	out := []string{}
	currency := hub.Currency
	if hub.ActiveMethod == MethodPerKM && hub.PerKM.RatePerKMMinor == 0 && hub.PerKM.BaseFeeMinor > 0 {
		out = append(out, "The per-km rate is ₦0, so distance does not change the fee.")
	}
	if hub.ActiveMethod == MethodFlat && hub.Flat.FeeMinor < 0 {
		out = append(out, "The flat fee cannot be negative.")
	}
	cap := hub.Limits.MaxFeeMinor
	if cap > 0 {
		base := hub.PerKM.BaseFeeMinor
		if hub.ActiveMethod == MethodFlat {
			base = hub.Flat.FeeMinor
		}
		if cap < base {
			out = append(out, fmt.Sprintf(
				"The maximum fee (%s) is lower than the base fee (%s), so every order pays the maximum.",
				FormatMoney(cap, currency), FormatMoney(base, currency),
			))
		}
	}
	if hub.ActiveMethod == MethodFlat && hub.Flat.FeeMinor == 0 && hub.Limits.FreeOverMinor == 0 {
		out = append(out, "Delivery is free for every order. That is allowed, but check that it is what you want.")
	}
	if hub.Limits.MaxDistanceKM <= 0 && hub.ActiveMethod != MethodFlat {
		out = append(out, "No maximum distance is set, so very far orders can be quoted. Add a limit to protect your margin.")
	}
	if hub.ActiveMethod == MethodZones {
		if len(hub.Zones) == 0 {
			out = append(out, "Add at least one zone so customers can get a price.")
		} else {
			if gap := hub.Zones[0].FromKM; gap > 0.001 {
				out = append(out, fmt.Sprintf("No zone covers 0–%s, so nearby orders are refused.", formatKMPlain(gap)))
			}
			last := hub.Zones[0].ToKM
			for _, zone := range hub.Zones[1:] {
				if zone.FromKM > last+0.001 {
					out = append(out, fmt.Sprintf("No zone covers %s–%s, so those orders are refused.",
						formatKMPlain(last), formatKMPlain(zone.FromKM)))
				}
				if zone.ToKM > last {
					last = zone.ToKM
				}
			}
			if hub.Limits.MaxDistanceKM > last+0.001 {
				out = append(out, fmt.Sprintf("No zone covers %s–%s, up to your distance limit.",
					formatKMPlain(last), formatKMPlain(hub.Limits.MaxDistanceKM)))
			}
		}
	}
	return out
}

// UpdateSetup autosaves wizard fields. A risky value warns but never blocks,
// because the merchant knows their own costs.
func (s *Service) UpdateSetup(ctx context.Context, businessID uuid.UUID, input UpdateSettingsInput) (*HubView, error) {
	settings, err := s.repo.EnsureSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	updates := map[string]any{}

	if input.Mode != nil {
		if err := validMode(*input.Mode); err != nil {
			return nil, err
		}
		updates["mode"] = *input.Mode
	}

	nextLat, nextLng := settings.OriginLat, settings.OriginLng
	if input.OriginLat != nil {
		nextLat = input.OriginLat
	}
	if input.OriginLng != nil {
		nextLng = input.OriginLng
	}
	if input.OriginLat != nil || input.OriginLng != nil {
		if nextLat == nil || nextLng == nil {
			return nil, apperrors.Invalid(fmt.Errorf("store latitude and longitude must be saved together"))
		}
		if *nextLat < -90 || *nextLat > 90 || *nextLng < -180 || *nextLng > 180 {
			return nil, apperrors.Invalid(fmt.Errorf("store location is outside the map"))
		}
		updates["origin_lat"] = *nextLat
		updates["origin_lng"] = *nextLng
	}
	if input.OriginAddress != nil {
		updates["origin_address"] = strings.TrimSpace(*input.OriginAddress)
	}
	if input.OriginPhone != nil {
		updates["origin_phone"] = strings.TrimSpace(*input.OriginPhone)
	}

	if input.ActiveMethod != nil {
		if err := validMethod(*input.ActiveMethod); err != nil {
			return nil, err
		}
		updates["active_method"] = *input.ActiveMethod
	}
	if input.FallbackMethod != nil {
		if *input.FallbackMethod != "" {
			if err := validMethod(*input.FallbackMethod); err != nil {
				return nil, err
			}
		}
		updates["fallback_method"] = *input.FallbackMethod
	}
	if input.RoadFactor != nil {
		if *input.RoadFactor <= 0 {
			return nil, apperrors.Invalid(fmt.Errorf("road factor must be greater than zero"))
		}
		updates["road_factor"] = *input.RoadFactor
	}
	if input.MaxDistanceKM != nil {
		if *input.MaxDistanceKM < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("maximum distance cannot be negative"))
		}
		updates["max_distance_km"] = *input.MaxDistanceKM
	}
	if input.NearMissKM != nil {
		if *input.NearMissKM < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("near-miss distance cannot be negative"))
		}
		updates["near_miss_km"] = *input.NearMissKM
	}
	// The assignment rule only changes which rider is picked; it never changes
	// a price, so it saves with the other delivery settings.
	if input.AssignmentRule != nil {
		rule := strings.ToLower(strings.TrimSpace(*input.AssignmentRule))
		switch rule {
		case "round_robin", "nearest", "broadcast":
			updates["assignment_rule"] = rule
		default:
			return nil, apperrors.Invalid(fmt.Errorf("assignment rule must be round_robin, nearest or broadcast"))
		}
	}
	for key, value := range map[string]*int64{
		"max_fee_minor":   input.MaxFeeMinor,
		"free_over_minor": input.FreeOverMinor,
		"min_order_minor": input.MinOrderMinor,
		"round_to_minor":  input.RoundToMinor,
	} {
		if value == nil {
			continue
		}
		if *value < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("%s cannot be negative", strings.ReplaceAll(key, "_", " ")))
		}
		updates[key] = *value
	}

	if len(updates) > 0 {
		if err := s.repo.UpdateSettings(ctx, businessID, updates); err != nil {
			return nil, err
		}
	}
	return s.GetHub(ctx, businessID)
}

// SaveMethod stores one method's numbers. Switching methods later restores
// these values instead of resetting them.
func (s *Service) SaveMethod(ctx context.Context, businessID uuid.UUID, rawMethod string, body []byte) (*HubView, error) {
	method := Method(strings.ToLower(strings.TrimSpace(rawMethod)))
	switch method {
	case MethodFlat:
		var cfg FlatConfig
		if err := json.Unmarshal(body, &cfg); err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("flat fee settings are not valid"))
		}
		if cfg.FeeMinor < 0 || cfg.FreeOverMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("flat fee and free-over amount cannot be negative"))
		}
		if err := s.repo.SaveMethodConfig(ctx, businessID, method, cfg); err != nil {
			return nil, err
		}
	case MethodPerKM:
		var cfg PerKMConfig
		if err := json.Unmarshal(body, &cfg); err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("per-km settings are not valid"))
		}
		if cfg.BaseFeeMinor < 0 || cfg.RatePerKMMinor < 0 || cfg.MinFeeMinor < 0 {
			return nil, apperrors.Invalid(fmt.Errorf("base fee, per-km rate and minimum fee cannot be negative"))
		}
		if err := s.repo.SaveMethodConfig(ctx, businessID, method, cfg); err != nil {
			return nil, err
		}
	default:
		return nil, apperrors.Invalid(fmt.Errorf("this pricing method is not available yet"))
	}
	return s.GetHub(ctx, businessID)
}

// SaveZones replaces every distance band in one save. The bands are validated
// together so an overlapping set can never be stored.
func (s *Service) SaveZones(ctx context.Context, businessID uuid.UUID, zones []ZoneView) (*HubView, error) {
	if err := ValidateZoneViews(zones); err != nil {
		return nil, apperrors.Invalid(err)
	}
	if _, err := s.repo.EnsureSettings(ctx, businessID); err != nil {
		return nil, err
	}
	if err := s.repo.ReplaceZones(ctx, businessID, ZoneViewsToModels(zones)); err != nil {
		return nil, err
	}
	// Bump the settings timestamp so cached quotes from the old bands are not
	// reused after a price change.
	if err := s.repo.UpdateSettings(ctx, businessID, map[string]any{}); err != nil {
		return nil, err
	}
	return s.GetHub(ctx, businessID)
}

// ConnectProvider saves an encrypted key and the pricing rule for one company.
func (s *Service) ConnectProvider(ctx context.Context, businessID uuid.UUID, input ProviderInput) (*HubView, error) {
	slug := strings.ToLower(strings.TrimSpace(input.Provider))
	if ProviderBySlug(slug) == nil {
		return nil, apperrors.Invalid(fmt.Errorf("unknown delivery company %q", input.Provider))
	}
	if input.MarkupType != "" && input.MarkupType != "none" && input.MarkupType != "flat" && input.MarkupType != "percent" {
		return nil, apperrors.Invalid(fmt.Errorf("markup must be none, flat or percent"))
	}
	if input.MarkupValue < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("markup cannot be negative"))
	}
	if s.encryptor == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("credential encryption is not configured"))
	}
	existing, err := s.repo.GetProviderLink(ctx, businessID, slug)
	if err != nil {
		return nil, err
	}
	apiKey := strings.TrimSpace(input.APIKey)
	webhookSecret := strings.TrimSpace(input.WebhookSecret)
	if apiKey == "" && existing != nil && strings.TrimSpace(existing.Credentials) != "" {
		if decrypted, decErr := s.encryptor.Decrypt(existing.Credentials); decErr == nil {
			var saved struct {
				APIKey        string `json:"api_key"`
				WebhookSecret string `json:"webhook_secret"`
			}
			_ = json.Unmarshal([]byte(decrypted), &saved)
			apiKey = saved.APIKey
			if webhookSecret == "" {
				webhookSecret = saved.WebhookSecret
			}
		}
	}
	if apiKey == "" {
		return nil, apperrors.Invalid(fmt.Errorf("enter the company's API key"))
	}
	raw, _ := json.Marshal(map[string]string{"api_key": apiKey, "webhook_secret": webhookSecret})
	encrypted, err := s.encryptor.Encrypt(string(raw))
	if err != nil {
		return nil, apperrors.Unavailable(fmt.Errorf("could not encrypt the provider key"))
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	priority := input.Priority
	if priority <= 0 {
		priority = 100
	}
	markupType := input.MarkupType
	if markupType == "" {
		markupType = "none"
	}
	link := ProviderLink{
		BusinessID:  businessID,
		Provider:    slug,
		Credentials: encrypted,
		Enabled:     enabled,
		MarkupType:  markupType,
		MarkupValue: input.MarkupValue,
		Priority:    priority,
	}
	if existing != nil {
		link.ID = existing.ID
		if input.MarkupType == "" {
			link.MarkupType = existing.MarkupType
			link.MarkupValue = existing.MarkupValue
		}
		if input.Priority <= 0 {
			link.Priority = existing.Priority
		}
		link.RecentResults = existing.RecentResults
		link.LastError = existing.LastError
		link.LastTestedAt = existing.LastTestedAt
	}
	if err := s.repo.SaveProviderLink(ctx, &link); err != nil {
		return nil, err
	}
	return s.GetHub(ctx, businessID)
}

// DeleteProvider disconnects a company and forgets its key.
func (s *Service) DeleteProvider(ctx context.Context, businessID uuid.UUID, provider string) (*HubView, error) {
	if err := s.repo.DeleteProviderLink(ctx, businessID, strings.ToLower(strings.TrimSpace(provider))); err != nil {
		return nil, err
	}
	return s.GetHub(ctx, businessID)
}

// TestProvider quotes a 5 km trip and records the result in the health list.
func (s *Service) TestProvider(ctx context.Context, businessID uuid.UUID, provider string) (ProviderQuote, error) {
	slug := strings.ToLower(strings.TrimSpace(provider))
	link, err := s.repo.GetProviderLink(ctx, businessID, slug)
	if err != nil {
		return ProviderQuote{}, err
	}
	if link == nil {
		return ProviderQuote{}, apperrors.Invalid(fmt.Errorf("connect the company first"))
	}
	credentials, err := s.decryptProviderCredentials(link)
	if err != nil {
		return ProviderQuote{}, err
	}
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return ProviderQuote{}, err
	}
	origin := Point{Lat: 6.5244, Lng: 3.3792}
	if hub.Origin != nil {
		origin = Point{Lat: hub.Origin.Lat, Lng: hub.Origin.Lng}
	}
	destination := Point{Lat: origin.Lat + 5/KMperDegreeLatitude, Lng: origin.Lng}
	quoteCtx, cancel := context.WithTimeout(ctx, ProviderTimeout)
	defer cancel()
	quote, quoteErr := ProviderBySlug(slug).Quote(quoteCtx, credentials, ProviderQuoteRequest{
		BusinessID:    businessID.String(),
		Origin:        origin,
		Destination:   destination,
		DistanceKM:    5,
		SubtotalMinor: defaultPreviewSubtotal,
		Currency:      hub.Currency,
	})
	s.recordProviderResult(ctx, businessID, link, quoteErr)
	if quoteErr != nil {
		return ProviderQuote{}, apperrors.Unavailable(fmt.Errorf("the company did not answer. Check the key and try again."))
	}
	return quote, nil
}

func (s *Service) decryptProviderCredentials(link *ProviderLink) (string, error) {
	if link == nil || strings.TrimSpace(link.Credentials) == "" {
		return "", apperrors.Invalid(fmt.Errorf("connect the company first"))
	}
	if s.encryptor == nil {
		return "", apperrors.Unavailable(fmt.Errorf("credential encryption is not configured"))
	}
	return s.encryptor.Decrypt(link.Credentials)
}

func (s *Service) recordProviderResult(ctx context.Context, businessID uuid.UUID, link *ProviderLink, callErr error) {
	var results []string
	_ = json.Unmarshal(link.RecentResults, &results)
	lastError := ""
	result := "ok"
	if callErr != nil {
		result = "fail"
		lastError = callErr.Error()
	}
	results = append(results, result)
	if len(results) > 10 {
		results = results[len(results)-10:]
	}
	raw, _ := json.Marshal(results)
	_ = s.repo.SaveProviderHealth(ctx, businessID, link.Provider, models.JSONB(raw), lastError, time.Now().UTC())
}

func (s *Service) GoLive(ctx context.Context, businessID uuid.UUID) (*HubView, error) {
	return s.activate(ctx, businessID)
}

func (s *Service) Resume(ctx context.Context, businessID uuid.UUID) (*HubView, error) {
	return s.activate(ctx, businessID)
}

func (s *Service) activate(ctx context.Context, businessID uuid.UUID) (*HubView, error) {
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if !checklistDone(hub.Checklist) {
		return nil, &SetupIncompleteError{Checklist: hub.Checklist}
	}
	if err := s.repo.UpdateStatus(ctx, businessID, StatusLive); err != nil {
		return nil, err
	}
	return s.GetHub(ctx, businessID)
}

func (s *Service) Pause(ctx context.Context, businessID uuid.UUID) (*HubView, error) {
	if err := s.repo.UpdateStatus(ctx, businessID, StatusPaused); err != nil {
		return nil, err
	}
	return s.GetHub(ctx, businessID)
}

// Preview prices three example deliveries with the real engine, so the
// merchant checks their numbers before going live.
func (s *Service) Preview(ctx context.Context, businessID uuid.UUID, subtotalMinor int64) (*PreviewView, error) {
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if subtotalMinor <= 0 {
		subtotalMinor = defaultPreviewSubtotal
	}
	store := storeFromHub(hub, true)
	origin := Point{Lat: 6.5244, Lng: 3.3792}
	if hub.Origin != nil {
		origin = Point{Lat: hub.Origin.Lat, Lng: hub.Origin.Lng}
	}

	maxKM := hub.Limits.MaxDistanceKM
	if maxKM <= 0 {
		maxKM = 12
	}
	examples := []struct {
		label string
		km    float64
	}{
		{"Near", math.Min(2, maxKM)},
		{"Medium", math.Min(6, maxKM*0.6)},
		{"Far", math.Min(12, maxKM*0.95)},
	}

	out := &PreviewView{
		SubtotalMinor: subtotalMinor,
		Currency:      hub.Currency,
		Examples:      make([]PreviewExample, 0, len(examples)),
	}
	for _, example := range examples {
		// Example distances are road kilometres; divide by the road factor so
		// the straight-line offset produces that road distance.
		factor := hub.RoadFactor
		if factor <= 0 {
			factor = DefaultRoadFactor
		}
		destination := Point{Lat: origin.Lat + (example.km/factor)/KMperDegreeLatitude, Lng: origin.Lng}
		quote, failure := GetDeliveryQuote(store, destination, Cart{SubtotalMinor: subtotalMinor, Currency: hub.Currency}, time.Now())
		row := PreviewExample{Label: example.label, DistanceKM: example.km}
		if failure != nil {
			row.Code = failure.Code
			row.MessageData = failure.MessageData
		} else {
			row.OK = true
			row.FeeMinor = quote.FeeMinor
			row.Currency = quote.Currency
		}
		out.Examples = append(out.Examples, row)
	}
	return out, nil
}

// TestQuote runs the same engine a customer would get for one pin, even before
// the store is live.
func (s *Service) TestQuote(ctx context.Context, businessID uuid.UUID, input TestQuoteInput) (*TestQuoteView, error) {
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return nil, err
	}
	subtotal := input.SubtotalMinor
	if subtotal <= 0 {
		subtotal = defaultPreviewSubtotal
	}
	store := storeFromHub(hub, true)
	quote, failure := GetDeliveryQuote(
		store,
		Point{Lat: input.Lat, Lng: input.Lng},
		Cart{SubtotalMinor: subtotal, Currency: hub.Currency},
		time.Now(),
	)
	if failure != nil {
		return &TestQuoteView{OK: false, Error: failure}, nil
	}
	return &TestQuoteView{OK: true, Quote: &quote}, nil
}

func storeFromHub(hub *HubView, forceLive bool) Store {
	status := hub.Status
	if forceLive {
		status = StatusLive
	}
	var origin *Point
	if hub.Origin != nil {
		origin = &Point{Lat: hub.Origin.Lat, Lng: hub.Origin.Lng}
	}
	return Store{
		Name:           hub.BusinessName,
		Currency:       hub.Currency,
		Status:         status,
		Mode:           hub.Mode,
		Origin:         origin,
		RoadFactor:     hub.RoadFactor,
		MaxDistanceKM:  hub.Limits.MaxDistanceKM,
		MaxFeeMinor:    hub.Limits.MaxFeeMinor,
		FreeOverMinor:  hub.Limits.FreeOverMinor,
		MinOrderMinor:  hub.Limits.MinOrderMinor,
		RoundToMinor:   hub.Limits.RoundToMinor,
		NearMissKM:     hub.Limits.NearMissKM,
		ActiveMethod:   hub.ActiveMethod,
		FallbackMethod: hub.FallbackMethod,
		Flat:           hub.Flat,
		PerKM:          hub.PerKM,
		Zones:          zoneModelsForQuote(hub.Zones),
		Hours:          ParseHours(hub.Hours),
		ConfigVersion:  hub.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

func checklistDone(items []ChecklistItem) bool {
	for _, item := range items {
		if !item.Done {
			return false
		}
	}
	return true
}

func validMode(mode Mode) error {
	switch mode {
	case ModeDeliveryPickup, ModeDeliveryOnly, ModePickupOnly:
		return nil
	default:
		return apperrors.Invalid(fmt.Errorf("unknown delivery mode"))
	}
}

func validMethod(method Method) error {
	switch method {
	case MethodFlat, MethodPerKM, MethodZones, MethodProvider:
		return nil
	default:
		return apperrors.Invalid(fmt.Errorf("unknown delivery method"))
	}
}

// Analytics returns the last N days of delivery numbers.
func (s *Service) Analytics(ctx context.Context, businessID uuid.UUID, days int) (*AnalyticsView, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	hub, err := s.GetHub(ctx, businessID)
	if err != nil {
		return nil, err
	}
	quotes, accepted, average, failed, err := s.repo.Analytics(ctx, businessID, time.Now().AddDate(0, 0, -days))
	if err != nil {
		return nil, err
	}
	return &AnalyticsView{
		Days:             days,
		QuoteCount:       quotes,
		AcceptedCount:    accepted,
		AverageFeeMinor:  average,
		DispatchFailures: failed,
		Currency:         hub.Currency,
	}, nil
}

// BookProviderForOrder books the paid order with its accepted provider. The
// order id is the client reference, so a retry cannot create a second trip.
func (s *Service) BookProviderOrder(ctx context.Context, businessID, orderID uuid.UUID) (string, error) {
	quote, err := s.repo.AcceptedProviderQuoteForOrder(ctx, businessID, orderID)
	if err != nil {
		return "", err
	}
	if quote == nil || quote.Method != MethodProvider || quote.Provider == "" {
		return "", nil
	}
	provider, existingRef, _, err := s.repo.ProviderBookingState(ctx, businessID, orderID)
	if err != nil {
		return "", err
	}
	if existingRef != "" {
		return existingRef, nil
	}
	if provider != "" && provider != quote.Provider {
		return "", apperrors.Invalid(fmt.Errorf("the delivery job belongs to another provider"))
	}
	link, err := s.repo.GetProviderLink(ctx, businessID, quote.Provider)
	if err != nil {
		return "", err
	}
	if link == nil {
		_ = s.repo.SaveProviderBooking(ctx, businessID, orderID, quote.Provider, "", "booking_failed")
		return "", apperrors.Invalid(fmt.Errorf("the delivery company is not connected"))
	}
	credentials, err := s.decryptProviderCredentials(link)
	if err != nil {
		_ = s.repo.SaveProviderBooking(ctx, businessID, orderID, quote.Provider, "", "booking_failed")
		return "", err
	}
	adapter := ProviderBySlug(quote.Provider)
	if adapter == nil {
		_ = s.repo.SaveProviderBooking(ctx, businessID, orderID, quote.Provider, "", "booking_failed")
		return "", apperrors.Invalid(fmt.Errorf("unknown delivery company %q", quote.Provider))
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, ProviderTimeout)
		booking, bookErr := adapter.Book(callCtx, credentials, ProviderBookingRequest{
			BusinessID: businessID.String(),
			OrderID:    orderID.String(),
			Reference:  orderID.String(),
		})
		cancel()
		if bookErr == nil {
			s.recordProviderResult(ctx, businessID, link, nil)
			if err := s.repo.SaveProviderBooking(ctx, businessID, orderID, quote.Provider, booking.Reference, "booked"); err != nil {
				return "", err
			}
			return booking.Reference, nil
		}
		lastErr = bookErr
		if attempt < 2 {
			time.Sleep(time.Duration(150*(attempt+1)) * time.Millisecond)
		}
	}
	s.recordProviderResult(ctx, businessID, link, lastErr)
	_ = s.repo.SaveProviderBooking(ctx, businessID, orderID, quote.Provider, "", "booking_failed")
	return "", apperrors.Unavailable(fmt.Errorf("the delivery company did not accept the booking: %w", lastErr))
}

// ProcessProviderWebhook verifies, stores and applies one provider event. A
// repeated event is stored once and changes nothing.
func (s *Service) ProcessProviderWebhook(ctx context.Context, linkID uuid.UUID, payload []byte, signature string) error {
	link, err := s.repo.GetProviderLinkByID(ctx, linkID)
	if err != nil {
		return err
	}
	if link == nil {
		return apperrors.Invalid(fmt.Errorf("unknown delivery company link"))
	}
	credentials, err := s.decryptProviderCredentials(link)
	if err != nil {
		return err
	}
	secret := providerWebhookSecret(credentials)
	if strings.TrimSpace(secret) == "" {
		return apperrors.Forbidden(fmt.Errorf("webhook secret is not configured for this delivery company"))
	}
	if !VerifyProviderSignature(payload, signature, secret) {
		return apperrors.Forbidden(fmt.Errorf("invalid provider webhook signature"))
	}
	adapter := ProviderBySlug(link.Provider)
	if adapter == nil {
		return apperrors.Invalid(fmt.Errorf("unknown delivery company %q", link.Provider))
	}
	event, err := adapter.ParseWebhook(payload)
	if err != nil {
		return apperrors.Invalid(err)
	}
	stored, err := s.repo.InsertProviderEvent(ctx, &ProviderEventRecord{
		BusinessID:  link.BusinessID,
		LinkID:      link.ID,
		Provider:    link.Provider,
		EventType:   event.Type,
		ProviderRef: event.Reference,
		Payload:     models.JSONB(payload),
	})
	if err != nil {
		return err
	}
	if !stored {
		return nil
	}
	deliveryID, previous, err := s.repo.DeliveryByProviderRef(ctx, link.BusinessID, event.Reference)
	if err != nil {
		return err
	}
	if deliveryID == uuid.Nil {
		return nil
	}
	status := deliveryStatusForProviderEvent(event.Type)
	if status == "" {
		return nil
	}
	note := "provider: " + event.Type
	if event.RiderName != "" {
		note += " (" + event.RiderName + ")"
	}
	providerStatus := event.Status
	if providerStatus == "" {
		providerStatus = event.Type
	}
	return s.repo.ApplyProviderDeliveryStatus(ctx, link.BusinessID, deliveryID, previous, status, providerStatus, note)
}

func deliveryStatusForProviderEvent(event string) string {
	switch event {
	case "rider_assigned":
		return "assigned"
	case "picked_up":
		return "picked_up"
	case "in_transit":
		return "in_transit"
	case "delivered":
		return "delivered"
	case "failed":
		return "failed"
	case "cancelled":
		return "cancelled"
	}
	return ""
}
