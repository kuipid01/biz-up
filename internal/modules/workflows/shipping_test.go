package workflows

import (
	"strings"
	"testing"

	"github.com/kuipid01/bizup/internal/database/models"
)

// setPlatformKeys gives every platform carrier a key so environment detection is
// deterministic inside a test.
func setPlatformKeys(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("SHIPPING_MODE", mode)
	t.Setenv("SHIPBUBBLE_LIVE_API_KEY", "shipbubble-live")
	t.Setenv("SHIPBUBBLE_SANDBOX_API_KEY", "shipbubble-sandbox")
	t.Setenv("TERMINAL_AFRICA_LIVE_API_KEY", "ta-live")
	t.Setenv("TERMINAL_AFRICA_SANDBOX_API_KEY", "ta-sandbox")
}

func catalogueEntryFor(t *testing.T, slug string) ProviderCatalogueEntry {
	t.Helper()
	entry, ok := catalogueEntry(slug)
	if !ok {
		t.Fatalf("%s missing from the provider catalogue", slug)
	}
	return entry
}

func connectedProvider(slug string, config string) Provider {
	return Provider{
		Slug:        slug,
		IsConnected: true,
		Config:      models.JSONB(config),
	}
}

func TestShipbubbleSandboxIsConfiguredButNotProduction(t *testing.T) {
	setPlatformKeys(t, "sandbox")

	view := shippingProviderView(shippingProviderInput{
		Entry: catalogueEntryFor(t, ProviderShipbubble),
		State: connectedProvider(ProviderShipbubble, `{
			"sender_address_code": 101,
			"receiver_address_codes": {"Lagos Mainland": 202},
			"category_id": 7
		}`),
		Currency: "NGN",
	})

	if !view.Connected || !view.Configured {
		t.Fatalf("a sandbox connection is still a configuration: %+v", view)
	}
	if !view.Eligible {
		t.Fatalf("Shipbubble supports Nigeria in NGN, got reasons %v", view.Reasons)
	}
	if view.Status != ProviderStatusConnected {
		t.Fatalf("status = %q, want %q (warnings: %v)", view.Status, ProviderStatusConnected, view.Warnings)
	}
	if view.Environment != "sandbox" {
		t.Fatalf("environment = %q, want sandbox", view.Environment)
	}
	if view.ProductionReady {
		t.Fatal("a sandbox connection must never be reported as production ready")
	}
}

func TestTerminalAfricaSandboxNeedsSetup(t *testing.T) {
	setPlatformKeys(t, "sandbox")

	view := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, ProviderTerminalAfrica),
		State:    connectedProvider(ProviderTerminalAfrica, `{}`),
		Currency: "NGN",
	})

	if !view.Eligible {
		t.Fatalf("Terminal Africa supports Nigeria in NGN, got reasons %v", view.Reasons)
	}
	if view.Status != ProviderStatusSetupRequired || !view.SetupRequired {
		t.Fatalf("status = %q, want setup_required", view.Status)
	}
	if len(view.Warnings) == 0 {
		t.Fatal("expected the pickup address and parcel preset to be listed as setup steps")
	}
	if view.ProductionReady {
		t.Fatal("a sandbox connection with missing setup must not be production ready")
	}
}

func TestSupportedProviderThatIsNotConfiguredIsAvailable(t *testing.T) {
	setPlatformKeys(t, "sandbox")

	view := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, ProviderShipbubble),
		State:    Provider{Slug: ProviderShipbubble},
		Currency: "NGN",
	})

	if view.Status != ProviderStatusAvailable {
		t.Fatalf("status = %q, want available", view.Status)
	}
	if !view.Eligible {
		t.Fatalf("support must not depend on configuration, got reasons %v", view.Reasons)
	}
	if view.Connected || view.Configured || view.SetupRequired {
		t.Fatalf("an unconfigured provider must not claim to be configured: %+v", view)
	}
}

func TestProviderWithUnsupportedCurrencyIsUnsupportedNotUnconfigured(t *testing.T) {
	setPlatformKeys(t, "sandbox")

	view := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, ProviderShipbubble),
		State:    Provider{Slug: ProviderShipbubble},
		Currency: "GHS",
	})

	if view.Status != ProviderStatusUnsupported {
		t.Fatalf("status = %q, want unsupported", view.Status)
	}
	if view.Eligible {
		t.Fatal("a currency mismatch must not be eligible")
	}
	if len(view.Reasons) != 1 || !strings.Contains(view.Reasons[0], "Quotes in NGN") {
		t.Fatalf("unexpected reasons: %v", view.Reasons)
	}
}

func TestProviderForAnotherCountryIsFilteredOut(t *testing.T) {
	bobgo := catalogueEntryFor(t, "bobgo")
	if coversLane(bobgo, "NG", "NG") {
		t.Fatal("Bob Go only serves ZA and must not be offered to an NG store")
	}
	if !coversLane(catalogueEntryFor(t, ProviderShipbubble), "NG", "NG") {
		t.Fatal("Shipbubble must cover the NG lane")
	}
}

func TestUnimplementedAdapterIsComingSoon(t *testing.T) {
	setPlatformKeys(t, "sandbox")

	view := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, "sendbox"),
		State:    Provider{Slug: "sendbox", IsConnected: true},
		Currency: "NGN",
	})

	if view.Status != ProviderStatusComingSoon {
		t.Fatalf("status = %q, want coming_soon", view.Status)
	}
	if view.Eligible {
		t.Fatal("a provider without an adapter must not be eligible")
	}
	if view.ProductionReady {
		t.Fatal("a provider without an adapter is never production ready")
	}
}

func TestLivePlatformCredentialsAreProductionReady(t *testing.T) {
	setPlatformKeys(t, "live")

	view := shippingProviderView(shippingProviderInput{
		Entry: catalogueEntryFor(t, ProviderShipbubble),
		State: connectedProvider(ProviderShipbubble, `{
			"sender_address_code": 101,
			"receiver_address_codes": {"Lagos Mainland": 202},
			"category_id": 7
		}`),
		Currency: "NGN",
	})

	if view.Environment != "production" {
		t.Fatalf("environment = %q, want production", view.Environment)
	}
	if !view.ProductionReady {
		t.Fatal("a complete, live Shipbubble setup is production ready")
	}
}

func TestLiveModeWithoutLiveKeyIsSandbox(t *testing.T) {
	setPlatformKeys(t, "live")
	t.Setenv("SHIPBUBBLE_LIVE_API_KEY", "")

	view := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, ProviderShipbubble),
		State:    connectedProvider(ProviderShipbubble, `{"sender_address_code": 101}`),
		Currency: "NGN",
	})

	if view.Environment != "sandbox" {
		t.Fatalf("environment = %q, want sandbox when only the sandbox key exists", view.Environment)
	}
	if view.ProductionReady {
		t.Fatal("falling back to the sandbox key must not be advertised as production")
	}
}

func TestMissingCredentialsSurfaceAsAnErrorNotAsUnsupported(t *testing.T) {
	setPlatformKeys(t, "live")
	t.Setenv("SHIPBUBBLE_LIVE_API_KEY", "")
	t.Setenv("SHIPBUBBLE_SANDBOX_API_KEY", "")

	view := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, ProviderShipbubble),
		State:    connectedProvider(ProviderShipbubble, `{"sender_address_code": 101}`),
		Currency: "NGN",
	})

	if view.Status != ProviderStatusError {
		t.Fatalf("status = %q, want error", view.Status)
	}
	if view.Problem == "" {
		t.Fatal("an error status must explain the problem")
	}
	if !view.Eligible {
		t.Fatal("missing credentials are a configuration problem, not a support gap")
	}
	if view.ProductionReady {
		t.Fatal("a provider without usable credentials is not production ready")
	}
}

func TestOwnFleetIsConfiguredByRidersNotAcknowledgement(t *testing.T) {
	setPlatformKeys(t, "sandbox")

	empty := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, ProviderBizUp),
		State:    Provider{Slug: ProviderBizUp},
		Riders:   0,
		Currency: "NGN",
	})
	if empty.Status != ProviderStatusAvailable {
		t.Fatalf("status = %q, want available before riders exist", empty.Status)
	}
	if empty.Environment != "" {
		t.Fatalf("own fleet has no external environment, got %q", empty.Environment)
	}

	ready := shippingProviderView(shippingProviderInput{
		Entry:    catalogueEntryFor(t, ProviderBizUp),
		State:    Provider{Slug: ProviderBizUp},
		Riders:   2,
		Currency: "NGN",
	})
	if ready.Status != ProviderStatusConnected || !ready.ProductionReady {
		t.Fatalf("a fleet with riders must be usable, got %+v", ready)
	}
	if ready.Riders != 2 {
		t.Fatalf("riders = %d, want 2", ready.Riders)
	}
}

// The page groups by status; one provider must never satisfy two groups.
func TestProviderStatusIsExclusive(t *testing.T) {
	setPlatformKeys(t, "sandbox")
	cases := []shippingProviderInput{
		{Entry: catalogueEntryFor(t, ProviderShipbubble), State: Provider{Slug: ProviderShipbubble}, Currency: "NGN"},
		{Entry: catalogueEntryFor(t, ProviderShipbubble), State: connectedProvider(ProviderShipbubble, `{}`), Currency: "NGN"},
		{Entry: catalogueEntryFor(t, ProviderTerminalAfrica), State: connectedProvider(ProviderTerminalAfrica, `{"pickup_address": "AD-1", "parcel_id": "PC-1"}`), Currency: "NGN"},
		{Entry: catalogueEntryFor(t, "sendbox"), State: Provider{Slug: "sendbox"}, Currency: "NGN"},
		{Entry: catalogueEntryFor(t, ProviderShipbubble), State: Provider{Slug: ProviderShipbubble}, Currency: "KES"},
	}
	valid := map[string]bool{
		ProviderStatusConnected:     true,
		ProviderStatusSetupRequired: true,
		ProviderStatusError:         true,
		ProviderStatusAvailable:     true,
		ProviderStatusUnsupported:   true,
		ProviderStatusComingSoon:    true,
	}
	for _, input := range cases {
		view := shippingProviderView(input)
		if !valid[view.Status] {
			t.Fatalf("%s produced unknown status %q", input.Entry.Slug, view.Status)
		}
		if view.SetupRequired != (view.Status == ProviderStatusSetupRequired) {
			t.Fatalf("%s: setup_required flag contradicts status %q", input.Entry.Slug, view.Status)
		}
		if view.ProductionReady && view.Status != ProviderStatusConnected {
			t.Fatalf("%s: production ready while status is %q", input.Entry.Slug, view.Status)
		}
	}
}

func TestSandboxSetupSheetEnvDoesNotImplyProduction(t *testing.T) {
	setPlatformKeys(t, "sandbox")
	creds, ok := platformProviderCredentials(ProviderTerminalAfrica)
	if !ok {
		t.Fatal("Terminal Africa should be platform managed with sandbox keys")
	}
	base, _ := creds["base_url"].(string)
	if !strings.Contains(base, "sandbox") || platformShippingEnvironment(ProviderTerminalAfrica) != "sandbox" {
		t.Fatalf("sandbox Terminal Africa credentials must resolve to the sandbox environment, got %q", platformShippingEnvironment(ProviderTerminalAfrica))
	}
}
