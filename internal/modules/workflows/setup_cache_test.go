package workflows

import (
	"testing"
	"time"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestReadProviderSetupCache(t *testing.T) {
	provider := Provider{Config: models.JSONB(`{
		"api_token": "ta_test",
		"setup_cache": {
			"saved_at": "2026-11-14T08:00:00Z",
			"addresses": [{"id": "AD-1", "name": "Main Warehouse"}],
			"parcels": [{"parcel_id": "PC-1", "description": "Small box", "weight_kg": 1.5}]
		}
	}`)}
	cache, ok := readProviderSetupCache(provider)
	if !ok {
		t.Fatal("expected a cached setup")
	}
	if len(cache.Addresses) != 1 || cache.Addresses[0].ID != "AD-1" {
		t.Fatalf("unexpected addresses: %+v", cache.Addresses)
	}
	if len(cache.Parcels) != 1 || cache.Parcels[0].ParcelID != "PC-1" {
		t.Fatalf("unexpected parcels: %+v", cache.Parcels)
	}
}

func TestMergeProviderSetupCacheKeepsPreviousParcelsOnFailure(t *testing.T) {
	previous := cachedProviderSetup{
		Parcels: []ProviderParcel{{ParcelID: "PC-OLD", Description: "Old box"}},
	}
	fresh := ProviderSetup{
		Addresses: []ProviderAddress{{ID: "AD-NEW"}},
		Warning:   "Terminal Africa did not return saved parcels",
	}
	merged := mergeProviderSetupCache(previous, fresh, time.Now().UTC())
	if len(merged.Parcels) != 1 || merged.Parcels[0].ParcelID != "PC-OLD" {
		t.Fatalf("previous parcels were lost: %+v", merged.Parcels)
	}
	if merged.Warning != "" {
		t.Fatalf("warning should clear once previous parcels are available: %q", merged.Warning)
	}
	if len(merged.Addresses) != 1 || merged.Addresses[0].ID != "AD-NEW" {
		t.Fatalf("fresh addresses were not kept: %+v", merged.Addresses)
	}
}

func TestMergeProviderSetupCacheWarnsWhenNoParcelsEverLoaded(t *testing.T) {
	fresh := ProviderSetup{
		Addresses: []ProviderAddress{{ID: "AD-1"}},
		Warning:   "parcels timed out",
	}
	merged := mergeProviderSetupCache(cachedProviderSetup{}, fresh, time.Now().UTC())
	if merged.Warning == "" {
		t.Fatal("expected the parcels warning to be cached")
	}
	if len(merged.Parcels) != 0 {
		t.Fatalf("unexpected parcels: %+v", merged.Parcels)
	}
}

func TestMergeProviderSetupCacheReplacesWhenRefreshSucceeds(t *testing.T) {
	previous := cachedProviderSetup{
		Parcels: []ProviderParcel{{ParcelID: "PC-OLD"}},
	}
	fresh := ProviderSetup{
		Addresses: []ProviderAddress{{ID: "AD-1"}},
		Parcels:   []ProviderParcel{{ParcelID: "PC-NEW"}, {ParcelID: "PC-2"}},
	}
	merged := mergeProviderSetupCache(previous, fresh, time.Now().UTC())
	if len(merged.Parcels) != 2 || merged.Parcels[0].ParcelID != "PC-NEW" {
		t.Fatalf("fresh parcels were not stored: %+v", merged.Parcels)
	}
	if merged.Warning != "" {
		t.Fatalf("unexpected warning: %q", merged.Warning)
	}
}

func TestProviderSetupCacheNeedsRefresh(t *testing.T) {
	now := time.Date(2026, time.November, 19, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		cache  cachedProviderSetup
		wanted bool
	}{
		{
			name:   "fresh lists are reused",
			cache:  cachedProviderSetup{SavedAt: now.Add(-4 * 24 * time.Hour)},
			wanted: false,
		},
		{
			name:   "lists older than five days are re-read",
			cache:  cachedProviderSetup{SavedAt: now.Add(-5*24*time.Hour - time.Minute)},
			wanted: true,
		},
		{
			name:   "a cached warning retries even when fresh",
			cache:  cachedProviderSetup{SavedAt: now.Add(-time.Minute), Warning: "parcels timed out"},
			wanted: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cache.needsRefresh(now); got != tc.wanted {
				t.Fatalf("needsRefresh=%v, want %v", got, tc.wanted)
			}
		})
	}
}
