package workflows

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	providerSetupCacheKey     = "setup_cache"
	providerSetupRefreshAfter = 2 * time.Minute
)

// cachedProviderSetup stores the last usable carrier setup lists. It lives in
// the provider's config so a restart or a slow upstream does not make the setup
// sheet start from nothing.
type cachedProviderSetup struct {
	SavedAt    time.Time          `json:"saved_at"`
	Addresses  []ProviderAddress  `json:"addresses"`
	Categories []ProviderCategory `json:"categories"`
	Parcels    []ProviderParcel   `json:"parcels"`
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

func (cache cachedProviderSetup) setup() ProviderSetup {
	return ProviderSetup{
		Addresses:  cache.Addresses,
		Categories: cache.Categories,
		Parcels:    cache.Parcels,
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
		s.logger.Warn("could not cache provider setup options", "provider", slug, "error", err)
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
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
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
