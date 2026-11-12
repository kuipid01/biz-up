package workflows

import (
	"strings"
	"testing"

	"github.com/kuipid01/bizup/internal/database/models"
)

func TestPlatformCredentialsFollowShippingMode(t *testing.T) {
	t.Setenv("SHIPBUBBLE_LIVE_API_KEY", "live-key")
	t.Setenv("SHIPBUBBLE_SANDBOX_API_KEY", "sandbox-key")
	t.Setenv("SHIPPING_MODE", "sandbox")
	creds, ok := platformProviderCredentials(ProviderShipbubble)
	if !ok || creds["api_token"] != "sandbox-key" {
		t.Fatalf("sandbox mode should use the sandbox key, got %v", creds)
	}

	t.Setenv("SHIPPING_MODE", "")
	creds, ok = platformProviderCredentials(ProviderShipbubble)
	if !ok || creds["api_token"] != "live-key" {
		t.Fatalf("default mode should use the live key, got %v", creds)
	}

	t.Setenv("SHIPBUBBLE_LIVE_API_KEY", "")
	creds, _ = platformProviderCredentials(ProviderShipbubble)
	if creds["api_token"] != "sandbox-key" {
		t.Fatalf("selected mode should fall back to the other key, got %v", creds)
	}

	t.Setenv("SHIPBUBBLE_SANDBOX_API_KEY", "")
	if _, ok := platformProviderCredentials(ProviderShipbubble); ok {
		t.Fatal("no keys configured must report the provider as unavailable")
	}
	if _, ok := platformProviderCredentials("sendbox"); ok {
		t.Fatal("providers without an adapter must never be platform managed")
	}
}

func TestPlatformCredentialsNeverOverrideMerchantKeys(t *testing.T) {
	t.Setenv("SHIPPING_MODE", "live")
	t.Setenv("SHIPBUBBLE_LIVE_API_KEY", "platform-key")

	provider := Provider{
		Slug:   ProviderShipbubble,
		Config: models.JSONB(`{"api_token":"merchant-key","sender_address_code":42,"category_id":0}`),
	}
	merged := providerConfigMap(provider)
	if merged["api_token"] != "merchant-key" {
		t.Fatalf("merchant token should win, got %v", merged["api_token"])
	}
	if merged["sender_address_code"] != float64(42) {
		t.Fatalf("merchant settings should survive the merge, got %v", merged["sender_address_code"])
	}

	blank := Provider{Slug: ProviderShipbubble, Config: models.JSONB(`{"api_token":"  "}`)}
	if got := providerConfigMap(blank)["api_token"]; got != "platform-key" {
		t.Fatalf("a blank saved token must not blank the platform key, got %v", got)
	}
}

func TestBookingWarningsNameWhatTheMerchantMustAdd(t *testing.T) {
	shipbubble := bookingWarnings(ProviderShipbubble, map[string]any{"api_token": "platform-key"})
	if len(shipbubble) != 3 {
		t.Fatalf("expected pickup, receiver and category warnings, got %v", shipbubble)
	}
	complete := bookingWarnings(ProviderShipbubble, map[string]any{
		"api_token":              "platform-key",
		"sender_address_code":    float64(11),
		"receiver_address_codes": map[string]any{"Lagos": float64(12)},
		"category_id":            float64(3),
	})
	if len(complete) != 0 {
		t.Fatalf("a fully configured provider should have no warnings, got %v", complete)
	}

	africa := bookingWarnings(ProviderTerminalAfrica, map[string]any{"api_token": "platform-key"})
	if len(africa) != 3 {
		t.Fatalf("expected pickup, parcel and delivery warnings, got %v", africa)
	}

	if warnings := bookingWarnings(ProviderBizUp, nil); len(warnings) != 0 {
		t.Fatalf("own fleet needs no booking configuration, got %v", warnings)
	}
}

func TestPlatformTerminalAfricaUsesMatchingHost(t *testing.T) {
	t.Setenv("SHIPPING_MODE", "sandbox")
	t.Setenv("TERMINAL_AFRICA_SANDBOX_API_KEY", "ta_sandbox_key")
	t.Setenv("TERMINAL_AFRICA_LIVE_API_KEY", "ta_live_key")

	config, ok := platformProviderCredentials(ProviderTerminalAfrica)
	if !ok {
		t.Fatal("platform credentials missing")
	}
	if config["api_token"] != "ta_sandbox_key" {
		t.Errorf("token = %v, want the sandbox key", config["api_token"])
	}
	if base, _ := config["base_url"].(string); !strings.Contains(base, "sandbox") {
		t.Errorf("base_url = %q, want the sandbox host so a sandbox key is not sent to production", base)
	}

	t.Setenv("SHIPPING_MODE", "live")
	liveConfig, ok := platformProviderCredentials(ProviderTerminalAfrica)
	if !ok {
		t.Fatal("platform credentials missing in live mode")
	}
	if liveConfig["api_token"] != "ta_live_key" {
		t.Errorf("token = %v, want the live key", liveConfig["api_token"])
	}
	if base, _ := liveConfig["base_url"].(string); base != "" {
		t.Errorf("base_url = %q, want the adapter default in live mode", base)
	}
}
