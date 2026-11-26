package workflows

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

const (
	providerSetupCacheKey = "setup_cache"
	// Carrier option lists (addresses, parcel presets, categories) barely change,
	// so a cached copy is served for five days before it is re-read in the
	// background. Waiting for the carrier on every visit is what made setup slow.
	providerSetupRefreshAfter = 5 * 24 * time.Hour
)

// cachedProviderSetup stores the last usable carrier setup lists. It lives in
// the provider's config so a restart or a slow upstream does not make the setup
// sheet start from nothing.
type cachedProviderSetup struct {
	SavedAt    time.Time          `json:"saved_at"`
	Addresses  []ProviderAddress  `json:"addresses"`
	Categories []ProviderCategory `json:"categories"`
	Parcels    []ProviderParcel   `json:"parcels"`
	ParcelMode bool               `json:"parcel_mode,omitempty"`
	Warning    string             `json:"warning,omitempty"`
}

func readProviderSetupCache(provider Provider) (cachedProviderSetup, bool) {
	var cache cachedProviderSetup
	if len(provider.Config) == 0 {
		return cache, false
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(provider.Config, &stored); err != nil {
		return cache, false
	}
	raw, ok := stored[providerSetupCacheKey]
	if !ok {
		return cache, false
	}
	if err := json.Unmarshal(raw, &cache); err != nil {
		return cache, false
	}
	if len(cache.Addresses) == 0 && len(cache.Categories) == 0 && len(cache.Parcels) == 0 {
		return cache, false
	}
	return cache, true
}

// needsRefresh reports whether the cached lists should be re-read: once they are
// older than the five-day window, or right away when the last read came back
// without a usable list (the parcels call timed out, for example).
func (cache cachedProviderSetup) needsRefresh(now time.Time) bool {
	if cache.Warning != "" {
		return true
	}
	return now.Sub(cache.SavedAt) >= providerSetupRefreshAfter
}

func (cache cachedProviderSetup) setup() ProviderSetup {
	return ProviderSetup{
		Addresses:  cache.Addresses,
		Categories: cache.Categories,
		Parcels:    cache.Parcels,
		ParcelMode: cache.ParcelMode,
		Warning:    cache.Warning,
	}
}

// mergeProviderSetupCache replaces the lists a successful call refreshed and
// keeps the previous parcels when the parcels request was the part that failed.
func mergeProviderSetupCache(previous cachedProviderSetup, fresh ProviderSetup, now time.Time) cachedProviderSetup {
	next := cachedProviderSetup{
		SavedAt:    now,
		Addresses:  fresh.Addresses,
		Categories: fresh.Categories,
		Parcels:    fresh.Parcels,
		ParcelMode: fresh.ParcelMode || previous.ParcelMode,
	}
	if fresh.Warning != "" && len(fresh.Parcels) == 0 {
		next.Parcels = previous.Parcels
	}
	if len(next.Parcels) == 0 && fresh.Warning != "" {
		next.Warning = fresh.Warning
	}
	return next
}

func (s *Service) saveProviderSetupCache(ctx context.Context, businessID uuid.UUID, slug string, previous cachedProviderSetup, fresh ProviderSetup) {
	merged := mergeProviderSetupCache(previous, fresh, time.Now().UTC())
	if err := s.repo.MergeProviderConfigValue(ctx, businessID, slug, providerSetupCacheKey, merged); err != nil {
		s.logger.With("service", "workflows").Warn("Provider setup options could not be cached",
			"event", "provider.setup_cache.failed",
			slog.Group("provider", "slug", slug, "business_id", businessID.String()),
			errorGroup("cache_write_failed", err.Error(), false),
		)
	}
}

// refreshProviderSetup updates the cache without making the current request
// wait for the carrier. Overlapping refreshes for the same provider collapse.
func (s *Service) refreshProviderSetup(ctx context.Context, businessID uuid.UUID, slug string, provider Provider, cached cachedProviderSetup) {
	key := businessID.String() + ":" + slug
	if _, loaded := s.setupRefreshing.LoadOrStore(key, true); loaded {
		return
	}
	go func() {
		defer s.setupRefreshing.Delete(key)
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		defer cancel()

		discoverer, err := newProviderDiscoverer(slug, providerConfigMap(provider))
		if err != nil {
			return
		}
		setup, err := discoverer.Discover(refreshCtx)
		if err != nil {
			return
		}
		s.saveProviderSetupCache(refreshCtx, businessID, slug, cached, setup)
	}()
}
