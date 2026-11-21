package workflows

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestScopeProviderSetupHidesSharedAccountAddresses(t *testing.T) {
	t.Setenv("SHIPBUBBLE_LIVE_API_KEY", "live-key")
	t.Setenv("SHIPBUBBLE_SANDBOX_API_KEY", "")
	t.Setenv("SHIPPING_MODE", "")

	leaked := ProviderSetup{
		Addresses: []ProviderAddress{{AddressCode: 42, Name: "Another merchant", Phone: "+2348000000000"}},
	}

	shared := scopeProviderSetup(Provider{Slug: ProviderShipbubble, Config: models.JSONB(`{}`)}, leaked)
	if len(shared.Addresses) != 0 {
		t.Fatalf("addresses on the shared platform account must not be shown: %+v", shared.Addresses)
	}

	own := scopeProviderSetup(
		Provider{Slug: ProviderShipbubble, Config: models.JSONB(`{"api_token": "merchant-key"}`)},
		leaked,
	)
	if len(own.Addresses) != 1 {
		t.Fatalf("a merchant's own carrier account addresses must stay: %+v", own.Addresses)
	}

	local := scopeProviderSetup(Provider{Slug: "sendbox"}, leaked)
	if len(local.Addresses) != 1 {
		t.Fatalf("providers without a platform account must keep their addresses: %+v", local.Addresses)
	}
}

// The setup cache was silently never written because the merge expression sent
// an untyped parameter to jsonb_build_object (SQLSTATE 42P18).
func TestMergeProviderConfigValueKeepsCredentials(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	t.Cleanup(func() { cleanup(t, db, businessID) })

	repo := NewRepository(db)
	if _, err := repo.SetProviderConnection(ctx, businessID, ProviderTerminalAfrica, "Terminal Africa", true, map[string]any{
		"api_token":      "ta_key",
		"pickup_address": "AD-1",
	}); err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	cache := map[string]any{
		"saved_at": time.Now().UTC(),
		"parcels":  []map[string]any{{"parcel_id": "PC-1", "description": "Small box"}},
	}
	if err := repo.MergeProviderConfigValue(ctx, businessID, ProviderTerminalAfrica, providerSetupCacheKey, cache); err != nil {
		t.Fatalf("merge provider config: %v", err)
	}

	provider, err := repo.GetProvider(ctx, businessID, ProviderTerminalAfrica)
	if err != nil {
		t.Fatalf("load provider: %v", err)
	}
	stored := map[string]any{}
	if err := json.Unmarshal(provider.Config, &stored); err != nil {
		t.Fatalf("decode provider config: %v", err)
	}
	if stored["api_token"] != "ta_key" || stored["pickup_address"] != "AD-1" {
		t.Fatalf("merge replaced other config keys: %+v", stored)
	}
	cached, ok := readProviderSetupCache(*provider)
	if !ok || len(cached.Parcels) != 1 || cached.Parcels[0].ParcelID != "PC-1" {
		t.Fatalf("setup cache was not stored: %+v", stored)
	}
}
