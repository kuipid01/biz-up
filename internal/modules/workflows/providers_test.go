package workflows

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func withShipbubbleServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	previous := shipbubbleAPIBase
	shipbubbleAPIBase = server.URL
	t.Cleanup(func() {
		shipbubbleAPIBase = previous
		server.Close()
	})
}

func shipbubbleCredentials() map[string]any {
	return map[string]any{
		"api_token":             "sb_test_token",
		"sender_address_code":   101,
		"receiver_address_code": 202,
		"category_id":           7,
		"package_dimension":     map[string]any{"length": 20, "width": 15, "height": 10},
		"unit_weight_kg":        0.5,
	}
}

func TestShipbubbleAdapterQuoteAndBook(t *testing.T) {
	businessID := uuid.New()
	var sawAuth, sawRateBody, sawLabelBody bool

	withShipbubbleServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sb_test_token" {
			t.Errorf("unexpected authorization header %q", r.Header.Get("Authorization"))
		}
		sawAuth = true
		switch r.URL.Path {
		case "/shipping/fetch_rates":
			sawRateBody = true
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode rate body: %v", err)
			}
			if body["sender_address_code"].(float64) != 101 {
				t.Errorf("sender code not sent: %v", body["sender_address_code"])
			}
			if body["reciever_address_code"].(float64) != 202 {
				t.Errorf("receiver code not sent: %v", body["reciever_address_code"])
			}
			items, _ := body["package_items"].([]any)
			if len(items) != 1 {
				t.Errorf("expected one package item, got %v", body["package_items"])
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"request_token":"tok_123","couriers":[
				{"courier_id":"kwik","courier_name":"Kwik","service_code":"kwik","delivery_eta":"2-3 hours","currency":"NGN","total":2800},
				{"courier_id":1,"courier_name":"GIG","service_code":"gig","delivery_eta":"1-2 days","currency":"NGN","total":1500.5}
			]}}`))
		case "/shipping/labels":
			sawLabelBody = true
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["request_token"] != "tok_123" || body["service_code"] != "gig" || body["courier_id"] != "1" {
				t.Errorf("unexpected label body: %v", body)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"order_id":"SB-1","status":"pending",
				"courier":{"name":"GIG"},"tracking_url":"https://track/1",
				"payment":{"shipping_fee":1500.5,"currency":"NGN","status":"completed"}}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})

	adapter, err := newDeliveryAdapter(ProviderShipbubble, shipbubbleCredentials(), nil)
	if err != nil {
		t.Fatalf("build adapter: %v", err)
	}

	quotes, err := adapter.Quote(context.Background(), businessID, DeliveryQuoteRequest{Zone: "Lekki", OrderTotalMinor: 5000000})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	if len(quotes) != 2 {
		t.Fatalf("expected 2 quotes, got %d", len(quotes))
	}
	if quotes[0].Partner != "GIG" || quotes[0].PriceMinor != 150050 {
		t.Errorf("quotes are not sorted by price: %+v", quotes)
	}
	if quotes[0].Currency != "NGN" || quotes[0].RequiresApproval != true {
		t.Errorf("unexpected quote metadata: %+v", quotes[0])
	}

	payload, err := decodeQuote(quotes[0].ID)
	if err != nil {
		t.Fatalf("decode quote: %v", err)
	}
	if payload.BusinessID != businessID.String() || payload.RequestToken != "tok_123" {
		t.Errorf("unexpected quote payload: %+v", payload)
	}

	booking, err := adapter.Book(context.Background(), businessID, payload)
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if booking["simulated"] != false || booking["provider_order_id"] != "SB-1" {
		t.Errorf("unexpected booking: %+v", booking)
	}
	if booking["tracking_url"] != "https://track/1" {
		t.Errorf("tracking url missing: %+v", booking)
	}
	if !sawAuth || !sawRateBody || !sawLabelBody {
		t.Errorf("not all shipbubble endpoints were called: auth=%v rates=%v labels=%v", sawAuth, sawRateBody, sawLabelBody)
	}
}

func TestShipbubbleAdapterRejectsBadKey(t *testing.T) {
	withShipbubbleServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"status":"failed","message":"No valid API key provided"}`))
	})
	adapter, err := newDeliveryAdapter(ProviderShipbubble, shipbubbleCredentials(), nil)
	if err != nil {
		t.Fatalf("build adapter: %v", err)
	}
	if _, err := adapter.Test(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401 error, got %v", err)
	}
	if _, err := adapter.Quote(context.Background(), uuid.New(), DeliveryQuoteRequest{Zone: "Lekki"}); err == nil {
		t.Fatal("expected quote to fail with a rejected key")
	}
}

// Only the credential gates adapter construction: platform activation must be
// able to verify the account before the merchant adds addresses and categories.
func TestShipbubbleConfigValidation(t *testing.T) {
	if _, err := newDeliveryAdapter(ProviderShipbubble, map[string]any{"sender_address_code": 1, "receiver_address_code": 2, "category_id": 3}, nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "api token") {
		t.Fatalf("expected a missing API token error, got %v", err)
	}

	cases := []struct {
		name string
		cfg  map[string]any
		want string
	}{
		{"missing sender", map[string]any{"api_token": "x", "receiver_address_code": 2, "category_id": 3}, "sender_address_code"},
		{"missing receiver", map[string]any{"api_token": "x", "sender_address_code": 1, "category_id": 3}, "receiver_address_code"},
		{"missing category", map[string]any{"api_token": "x", "sender_address_code": 1, "receiver_address_code": 2}, "category_id"},
	}
	for _, tc := range cases {
		adapter, err := newDeliveryAdapter(ProviderShipbubble, tc.cfg, nil)
		if err != nil {
			t.Fatalf("%s: the token alone should build the adapter, got %v", tc.name, err)
		}
		if _, err := adapter.Quote(context.Background(), uuid.New(), DeliveryQuoteRequest{Zone: "Lekki"}); err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.want) {
			t.Errorf("%s: expected quote error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestQuoteDecodeRejectsTampering(t *testing.T) {
	if _, err := decodeQuote("not-a-quote"); err == nil {
		t.Fatal("expected invalid quote id to be rejected")
	}
	if _, err := decodeQuote("q1_%%%"); err == nil {
		t.Fatal("expected malformed quote id to be rejected")
	}
}

func TestUnknownProviderHasNoAdapter(t *testing.T) {
	if _, err := newDeliveryAdapter("gig", nil, nil); err == nil || !strings.Contains(err.Error(), "no delivery adapter") {
		t.Fatalf("expected missing adapter error, got %v", err)
	}
}

func TestBiztikaRiderAdapterTest(t *testing.T) {
	adapter, err := newDeliveryAdapter(ProviderBizUp, nil, nil)
	if err != nil {
		t.Fatalf("build rider adapter: %v", err)
	}
	if _, err := adapter.Test(context.Background()); err != nil {
		t.Fatalf("rider adapter test: %v", err)
	}
}

func TestProviderCatalogueSeparatesListedFromReady(t *testing.T) {
	entries := ProviderCatalogue()
	if len(entries) < 12 {
		t.Fatalf("expected the multi-country catalogue, got %d entries", len(entries))
	}
	ready := 0
	countries := map[string]bool{}
	for _, entry := range entries {
		if entry.AdapterReady {
			ready++
			if entry.Slug != ProviderShipbubble && entry.Slug != ProviderBizUp && entry.Slug != ProviderTerminalAfrica {
				t.Errorf("unexpected ready provider %s", entry.Slug)
			}
		}
		for _, country := range entry.Countries {
			countries[country] = true
		}
	}
	if ready != 3 {
		t.Fatalf("expected exactly three adapter-ready providers, got %d", ready)
	}
	for _, want := range []string{"NG", "ZA", "GH", "KE"} {
		if !countries[want] {
			t.Errorf("catalogue is missing country %s", want)
		}
	}
}

func TestShipbubbleDiscoverSetupOptions(t *testing.T) {
	withShipbubbleServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shipping/address":
			_, _ = w.Write([]byte(`{"status":"success","data":{"results":[
				{"address_code":111,"address_data":{"name":"Sender Hub","formatted_address":"1 Adeola Odeku St, Lagos","phone":"+2348000000001"}},
				{"address_code":222,"address_data":{"name":"Ada Obi","formatted_address":"4 Michael Olawale-Cole Dr, Lekki","phone":"+2348000000002"}}
			]}}`))
		case "/shipping/labels/categories":
			_, _ = w.Write([]byte(`{"status":"success","data":[
				{"category_id":1,"category":"Light weight items"},
				{"category_id":2,"category":"Fashion wears"}
			]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})

	discoverer, err := newProviderDiscoverer(ProviderShipbubble, map[string]any{"api_token": "sb_test"})
	if err != nil {
		t.Fatalf("build discoverer: %v", err)
	}
	setup, err := discoverer.Discover(context.Background())
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(setup.Addresses) != 2 || setup.Addresses[0].AddressCode != 111 {
		t.Fatalf("unexpected addresses: %+v", setup.Addresses)
	}
	if setup.Addresses[1].Address != "4 Michael Olawale-Cole Dr, Lekki" {
		t.Errorf("address formatting not mapped: %+v", setup.Addresses[1])
	}
	if len(setup.Categories) != 2 || setup.Categories[1].Category != "Fashion wears" {
		t.Fatalf("unexpected categories: %+v", setup.Categories)
	}
	if _, err := newProviderDiscoverer(ProviderShipbubble, map[string]any{}); err == nil {
		t.Fatal("expected missing token to be rejected")
	}
	if _, err := newProviderDiscoverer(ProviderBizUp, nil); err == nil {
		t.Fatal("expected unsupported discovery to be rejected")
	}
}

func terminalAfricaCredentials(baseURL string) map[string]any {
	return map[string]any{
		"api_token":        "ta_test_token",
		"base_url":         baseURL,
		"pickup_address":   "AD-PICKUP",
		"delivery_address": "AD-DROP",
		"parcel_id":        "PC-100",
		"pickup_option":    "pickup",
		"currency":         "NGN",
	}
}

func TestTerminalAfricaAdapterQuoteBookTrack(t *testing.T) {
	businessID := uuid.New()
	var sawRates, sawPickup, sawTrack bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ta_test_token" {
			t.Errorf("unexpected authorization header %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/rates/shipment":
			sawRates = true
			query := r.URL.Query()
			if query.Get("pickup_address") != "AD-PICKUP" || query.Get("delivery_address") != "AD-DROP" {
				t.Errorf("unexpected rate addresses: %s", r.URL.RawQuery)
			}
			if query.Get("parcel_id") != "PC-100" || query.Get("currency") != "NGN" {
				t.Errorf("unexpected rate parcel/currency: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"status":true,"data":[
				{"rate_id":"RT-2","amount":18500.5,"carrier_id":"car_2","carrier_name":"DHL Express","delivery_time":"Within 3 days","currency":"NGN"},
				{"rate_id":"RT-1","amount":9000,"carrier_id":"car_1","carrier_name":"GIGL","delivery_time":"2-3 days","currency":"NGN"}
			]}`))
		case r.URL.Path == "/shipments/pickup" && r.Method == http.MethodPost:
			sawPickup = true
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode pickup body: %v", err)
			}
			if body["rate_id"] != "RT-1" || body["pickup_option"] != "pickup" {
				t.Errorf("unexpected pickup body: %v", body)
			}
			// Mirrors the live sandbox payload: `carrier` is a bare carrier
			// reference, there is no top-level shipment_cost, and the booked
			// rate is echoed under metadata.selected_rate.
			_, _ = w.Write([]byte(`{"status":true,"data":{"shipment_id":"SH-9001","status":"confirmed",
				"carrier":"CA-GIGL","shipment_cost_currency":"NGN",
				"extras":{"tracking_number":"GIG-123","tracking_url":"https://track/9001"},
				"metadata":{"selected_rate":{"amount":9000,"currency":"NGN","carrier_name":"GIGL"}}}}`))
		case r.URL.Path == "/shipments/track/SH-9001":
			sawTrack = true
			_, _ = w.Write([]byte(`{"status":true,"data":{"shipment_id":"SH-9001","status":"in_transit",
				"carrier_tracking_number":"GIG-123","tracking_status":{"code":"IT"},
				"events":[{"status":"picked_up","location":"Lagos"}]}}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	adapter, err := newDeliveryAdapter(ProviderTerminalAfrica, terminalAfricaCredentials(server.URL), nil)
	if err != nil {
		t.Fatalf("build adapter: %v", err)
	}
	quotes, err := adapter.Quote(context.Background(), businessID, DeliveryQuoteRequest{Zone: "Lekki", OrderTotalMinor: 5000000})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	if len(quotes) != 2 || quotes[0].Partner != "GIGL" || quotes[0].PriceMinor != 900000 {
		t.Fatalf("unexpected terminal africa quotes: %+v", quotes)
	}
	payload, err := decodeQuote(quotes[0].ID)
	if err != nil {
		t.Fatalf("decode quote: %v", err)
	}
	if payload.RateID != "RT-1" || payload.Provider != ProviderTerminalAfrica {
		t.Errorf("unexpected quote payload: %+v", payload)
	}

	booking, err := adapter.Book(context.Background(), businessID, payload)
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	if booking["provider_order_id"] != "SH-9001" || booking["tracking_number"] != "GIG-123" {
		t.Errorf("unexpected booking: %+v", booking)
	}
	if booking["shipping_fee_minor"] != int64(900000) || booking["tracking_url"] != "https://track/9001" {
		t.Errorf("unexpected booking fee/tracking: %+v", booking)
	}
	if booking["courier"] != "GIGL" {
		t.Errorf("expected courier from the booked rate, got %+v", booking["courier"])
	}

	tracker, ok := adapter.(shipmentTracker)
	if !ok {
		t.Fatal("terminal africa adapter does not implement tracking")
	}
	tracking, err := tracker.Track(context.Background(), "SH-9001")
	if err != nil {
		t.Fatalf("track: %v", err)
	}
	if tracking["status"] != "in_transit" || tracking["tracking_number"] != "GIG-123" {
		t.Errorf("unexpected tracking: %+v", tracking)
	}
	if !sawRates || !sawPickup || !sawTrack {
		t.Errorf("not all endpoints called: rates=%v pickup=%v track=%v", sawRates, sawPickup, sawTrack)
	}
}

func TestTerminalAfricaDiscoverAndTest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/addresses":
			_, _ = w.Write([]byte(`{"status":true,"data":{"addresses":[
				{"address_id":"AD-1","name":"Main Warehouse","line1":"1 Allen Avenue","city":"Lagos","state":"Lagos","country":"NGA","phone":"+2348000000001"},
				{"address_id":"AD-2","first_name":"Ada","last_name":"Obi","line1":"4 Admiralty Way","city":"Lekki","state":"Lagos","country":"NGA"}
			],"pagination":{"total":2}}}`))
		case "/parcels":
			_, _ = w.Write([]byte(`{"status":true,"data":{"parcels":[
				{"parcel_id":"PC-1","description":"Small box","total_weight":1.5},
				{"parcel_id":"PC-2","description":"Medium box","weight":3}
			]}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	discoverer, err := newProviderDiscoverer(ProviderTerminalAfrica, map[string]any{
		"api_token": "ta_test_token",
		"base_url":  server.URL,
	})
	if err != nil {
		t.Fatalf("build discoverer: %v", err)
	}
	setup, err := discoverer.Discover(context.Background())
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(setup.Addresses) != 2 || setup.Addresses[0].ID != "AD-1" {
		t.Fatalf("unexpected addresses: %+v", setup.Addresses)
	}
	if setup.Addresses[1].Name != "Ada Obi" {
		t.Errorf("name fallback not applied: %+v", setup.Addresses[1])
	}
	if len(setup.Parcels) != 2 || setup.Parcels[1].WeightKG != 3 {
		t.Fatalf("unexpected parcels: %+v", setup.Parcels)
	}

	adapter, err := newDeliveryAdapter(ProviderTerminalAfrica, terminalAfricaCredentials(server.URL), nil)
	if err != nil {
		t.Fatalf("build adapter: %v", err)
	}
	message, err := adapter.Test(context.Background())
	if err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if !strings.Contains(message, "2 saved") {
		t.Errorf("unexpected connection message: %s", message)
	}
}

func TestTerminalAfricaSetupKeepsAddressesWhenParcelsFail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/addresses":
			_, _ = w.Write([]byte(`{"status":true,"data":{"addresses":[
				{"address_id":"AD-1","name":"Main Warehouse","line1":"1 Allen Avenue","city":"Lagos","state":"Lagos","country":"NGA"}
			]}}`))
		case "/parcels":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"status":false,"message":"parcels service unavailable"}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	discoverer, err := newProviderDiscoverer(ProviderTerminalAfrica, map[string]any{
		"api_token": "ta_test_token",
		"base_url":  server.URL,
	})
	if err != nil {
		t.Fatalf("build discoverer: %v", err)
	}
	setup, err := discoverer.Discover(context.Background())
	if err != nil {
		t.Fatalf("discover should keep addresses when parcels fail: %v", err)
	}
	if len(setup.Addresses) != 1 || setup.Addresses[0].ID != "AD-1" {
		t.Fatalf("unexpected addresses: %+v", setup.Addresses)
	}
	if len(setup.Parcels) != 0 {
		t.Fatalf("unexpected parcels: %+v", setup.Parcels)
	}
	if !strings.Contains(setup.Warning, "saved parcel presets") {
		t.Fatalf("missing parcels warning: %q", setup.Warning)
	}
}

func TestTerminalAfricaRejectsBadKeyAndConfig(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"status":false,"message":"Unauthorized"}`))
	}))
	defer server.Close()
	adapter, err := newDeliveryAdapter(ProviderTerminalAfrica, terminalAfricaCredentials(server.URL), nil)
	if err != nil {
		t.Fatalf("build adapter: %v", err)
	}
	if _, err := adapter.Test(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401 error, got %v", err)
	}

	cases := []struct {
		name string
		cfg  map[string]any
		want string
	}{
		{"missing token", map[string]any{"pickup_address": "a", "delivery_address": "b", "parcel_id": "p"}, "api token"},
		{"missing pickup", map[string]any{"api_token": "x", "delivery_address": "b", "parcel_id": "p"}, "pickup_address"},
		{"missing delivery", map[string]any{"api_token": "x", "pickup_address": "a", "parcel_id": "p"}, "delivery_address"},
		{"missing parcel", map[string]any{"api_token": "x", "pickup_address": "a", "delivery_address": "b"}, "parcel_id"},
		{"bad pickup option", map[string]any{"api_token": "x", "pickup_address": "a", "delivery_address": "b", "parcel_id": "p", "pickup_option": "teleport"}, "pickup_option"},
	}
	for _, tc := range cases {
		if tc.name == "missing token" {
			if _, err := newDeliveryAdapter(ProviderTerminalAfrica, tc.cfg, nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Errorf("%s: expected construction error containing %q, got %v", tc.name, tc.want, err)
			}
			continue
		}
		adapter, err := newDeliveryAdapter(ProviderTerminalAfrica, tc.cfg, nil)
		if err != nil {
			t.Fatalf("%s: the token alone should build the adapter, got %v", tc.name, err)
		}
		if _, err := adapter.Quote(context.Background(), uuid.New(), DeliveryQuoteRequest{Zone: "Lekki"}); err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.want) {
			t.Errorf("%s: expected quote error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

type captureSender struct {
	message email.Message
	sent    bool
}

func (s *captureSender) Send(_ context.Context, message email.Message) error {
	s.message = message
	s.sent = true
	return nil
}

func (s *captureSender) SendWithID(ctx context.Context, message email.Message) (string, error) {
	if err := s.Send(ctx, message); err != nil {
		return "", err
	}
	return "capture-1", nil
}

func TestEmailNotifierSendsThroughMailSender(t *testing.T) {
	sender := &captureSender{}
	notifier := EmailNotifier{Sender: sender}
	id, err := notifier.Send(context.Background(), uuid.New(), "email", "ada@example.com", "Your order is on the way\nTrack it in your account.")
	if err != nil {
		t.Fatalf("send email: %v", err)
	}
	if id == "" || !sender.sent {
		t.Fatalf("email was not handed to the sender: id=%q sent=%v", id, sender.sent)
	}
	if sender.message.To != "ada@example.com" {
		t.Errorf("unexpected recipient: %q", sender.message.To)
	}
	if sender.message.Subject != "Your order is on the way" {
		t.Errorf("unexpected subject: %q", sender.message.Subject)
	}
}

func TestChannelNotifierRoutesAndRejectsUnknown(t *testing.T) {
	sender := &captureSender{}
	notifier := ChannelNotifier{"email": EmailNotifier{Sender: sender}}
	if _, err := notifier.Send(context.Background(), uuid.New(), "email", "ada@example.com", "Hello"); err != nil {
		t.Fatalf("route email: %v", err)
	}
	if !sender.sent {
		t.Fatal("email notifier was not called")
	}
	if _, err := notifier.Send(context.Background(), uuid.New(), "sms", "+2348000000000", "Hello"); err == nil {
		t.Fatal("expected unconfigured channel to fail")
	}
}

func TestSupportReasonsCoverCurrencyAndAdapterOnly(t *testing.T) {
	entries := map[string]ProviderCatalogueEntry{}
	for _, entry := range ProviderCatalogue() {
		entries[entry.Slug] = entry
	}
	shipbubble := entries[ProviderShipbubble]

	if reasons := supportReasons(shipbubble, "NGN"); len(reasons) != 0 {
		t.Fatalf("a supported carrier in the business currency must have no support gaps, got %v", reasons)
	}
	if reasons := supportReasons(shipbubble, "ZAR"); len(reasons) != 1 || !strings.Contains(reasons[0], "Quotes in NGN") {
		t.Fatalf("currency mismatch should be explained, got %v", reasons)
	}
	bobgo := entries["bobgo"]
	reasons := supportReasons(bobgo, "NGN")
	if len(reasons) != 2 {
		t.Fatalf("listed ZAR provider on an NGN business should be locked twice, got %v", reasons)
	}
	joined := strings.Join(reasons, " | ")
	if !strings.Contains(joined, "Adapter not available yet") || !strings.Contains(joined, "Quotes in ZAR") {
		t.Fatalf("unexpected support reasons: %v", reasons)
	}

	// Configuration is a merchant action, never a support gap: an unconfigured
	// Shipbubble still supports Nigeria in NGN.
	if reasons := supportReasons(shipbubble, "NGN"); len(reasons) != 0 {
		t.Fatalf("support must not depend on activation, got %v", reasons)
	}
}

func TestShippingFilteringDropsProvidersOutsideTheStoreCountry(t *testing.T) {
	entries := map[string]ProviderCatalogueEntry{}
	for _, entry := range ProviderCatalogue() {
		entries[entry.Slug] = entry
	}
	if !coversLane(entries[ProviderShipbubble], "NG", "NG") {
		t.Fatal("Shipbubble should cover an NG store")
	}
	for _, slug := range []string{"bobgo", "pargo", "shaq_express", "swoove", "glovo", "wells_fargo"} {
		if coversLane(entries[slug], "NG", "NG") {
			t.Errorf("%s does not serve NG and must be filtered out", slug)
		}
	}
	if !coversLane(entries["dhl_express"], "NG", "NG") {
		t.Fatal("international carriers that list NG should stay visible")
	}
}

func TestShippingCoverageOnlyCountsReadyAdapters(t *testing.T) {
	coverage := buildCoverage(ProviderCatalogue())
	if !containsCountry(coverage.OriginCountries, "NG") {
		t.Fatalf("expected NG to be bookable, got %v", coverage.OriginCountries)
	}
	for _, country := range []string{"ZA", "GH", "KE"} {
		if containsCountry(coverage.OriginCountries, country) {
			t.Errorf("%s has no adapter ready but was advertised as bookable", country)
		}
	}
	if !containsCountry(coverage.Lanes["NG"], "NG") {
		t.Fatalf("expected an NG to NG lane, got %v", coverage.Lanes)
	}
}

func TestShipbubbleCreateAddressFallsBackToTextWhenPointFails(t *testing.T) {
	var attempts int
	var sawCoords, sawText bool
	withShipbubbleServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/shipping/address/validate" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		attempts++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if _, ok := body["latitude"]; ok {
			sawCoords = true
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status":"failed","message":"Invalid request parameters","errors":["No matching address found"]}`))
			return
		}
		sawText = true
		if address, _ := body["address"].(string); !strings.Contains(address, "Lagos State") {
			t.Errorf("address string missing city/state/country: %q", address)
		}
		_, _ = w.Write([]byte(`{"status":"success","message":"Validation successful","data":{"name":"Stephen Adegoke","phone":"08026643200","formatted_address":"Abule Egba, Lagos, Nigeria","address_code":55566677}}`))
	})

	adapter := &shipbubbleAdapter{
		cfg:    shipbubbleConfig{APIToken: "sb_test_token"},
		client: &http.Client{},
		base:   shipbubbleAPIBase,
	}
	address, err := adapter.CreateAddress(context.Background(), AddressInput{
		Name:      "Stephen Adegoke",
		Phone:     "08026643200",
		Email:     "kuipid01@gmail.com",
		Address:   "Abule Egba",
		City:      "Abule Egba",
		State:     "Lagos State",
		Country:   "NG",
		Latitude:  6.65785038428363,
		Longitude: 3.275501269606301,
	})
	if err != nil {
		t.Fatalf("CreateAddress: %v", err)
	}
	if address.AddressCode != 55566677 {
		t.Errorf("address code = %d, want 55566677", address.AddressCode)
	}
	if attempts != 2 || !sawCoords || !sawText {
		t.Errorf("attempts=%d coords=%v text=%v, want a point attempt then a text attempt", attempts, sawCoords, sawText)
	}
}

func TestShipbubbleCreateAddressReportsUnverifiableAddressAsInvalid(t *testing.T) {
	withShipbubbleServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","message":"Validation successful","data":null}`))
	})

	adapter := &shipbubbleAdapter{
		cfg:    shipbubbleConfig{APIToken: "sb_test_token"},
		client: &http.Client{},
		base:   shipbubbleAPIBase,
	}
	_, err := adapter.CreateAddress(context.Background(), AddressInput{
		Name: "Stephen Adegoke", Phone: "08026643200", Email: "kuipid01@gmail.com",
		Address: "Abule Egba", City: "Abule Egba", State: "Lagos State", Country: "NG",
	})
	if err == nil {
		t.Fatal("expected an error when Shipbubble returns no address code")
	}
	status, ok := apperrors.HTTPStatus(err)
	if !ok || status != http.StatusBadRequest {
		t.Fatalf("status = %d (classified=%v), want 400 so the merchant sees the reason", status, ok)
	}
}

func TestCarrierAddressUpdatesUseEachProviderShape(t *testing.T) {
	var shipbubbleBody map[string]any
	withShipbubbleServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/shipping/address/987654" {
			t.Errorf("shipbubble update hit %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&shipbubbleBody)
		_, _ = w.Write([]byte(`{"status":"success","message":"Address updated successfully","data":{}}`))
	})
	shipbubble := &shipbubbleAdapter{
		cfg:    shipbubbleConfig{APIToken: "sb_test_token"},
		client: &http.Client{},
		base:   shipbubbleAPIBase,
	}
	if err := shipbubble.UpdateAddress(context.Background(), "987654", AddressInput{
		Name: "Stephen Warehouse", Phone: "08026643200", Email: "kuipid01@gmail.com",
		Address: "1 Marina Road", City: "Lagos Island", State: "Lagos State", Country: "NG",
	}); err != nil {
		t.Fatalf("shipbubble UpdateAddress: %v", err)
	}
	for _, key := range []string{"name", "phone", "email"} {
		if shipbubbleBody[key] == nil {
			t.Errorf("shipbubble payload missing %q: %v", key, shipbubbleBody)
		}
	}

	var taMethod, taPath string
	var taBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taMethod, taPath = r.Method, r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&taBody)
		_, _ = w.Write([]byte(`{"status":true,"message":"Address updated successfully","data":{}}`))
	}))
	defer server.Close()

	terminal := &terminalAfricaAdapter{
		cfg:    terminalAfricaConfig{APIToken: "ta_test_token", BaseURL: server.URL},
		client: &http.Client{},
	}
	if err := terminal.UpdateAddress(context.Background(), "AD-1", AddressInput{
		Name: "Stephen Warehouse", Phone: "08026643200",
		Address: "1 Marina Road", City: "Lagos Island", State: "Lagos State", Country: "NG",
	}); err != nil {
		t.Fatalf("terminal africa UpdateAddress: %v", err)
	}
	if taMethod != http.MethodPut || taPath != "/addresses/AD-1" {
		t.Errorf("terminal africa update hit %s %s", taMethod, taPath)
	}
	if taBody["line1"] != "1 Marina Road" || taBody["city"] != "Lagos Island" || taBody["first_name"] != "Stephen" {
		t.Errorf("terminal africa payload wrong: %v", taBody)
	}
}
