package deliverywebhook

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"testing"
)

const testSecret = "sk_test_webhook_secret"

func sign(secret string, body []byte) string {
	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestParseShipbubblePayload(t *testing.T) {
	body := []byte(`{"event":"shipment.status.changed","order_id":"SB-6BAD4363F17C","status":"in_transit","courier":{"name":"Darum NG","tracking_code":"2232"}}`)

	event, err := Parse(Shipbubble, body)
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if event.ProviderOrderID != "SB-6BAD4363F17C" {
		t.Errorf("unexpected order id %q", event.ProviderOrderID)
	}
	if event.Status != "in_transit" {
		t.Errorf("unexpected status %q", event.Status)
	}
	if event.TrackingNumber != "2232" {
		t.Errorf("unexpected tracking number %q", event.TrackingNumber)
	}
	if got := CanonicalStatus(Shipbubble, event.Status); got != "in_transit" {
		t.Errorf("canonical status = %q", got)
	}
	if got := CanonicalStatus(Shipbubble, "completed"); got != "delivered" {
		t.Errorf("completed should map to delivered, got %q", got)
	}
}

func TestParseTerminalAfricaPayload(t *testing.T) {
	body := []byte(`{"event":"shipment.delivered","data":{"shipment_id":"SH-40208776515","status":"delivered","tracking_number":"7412089553","extras":{"tracking_number":"7412089553","tracking_url":"https://track.terminal.africa/SH-40208776515"}}}`)

	event, err := Parse(TerminalAfrica, body)
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if event.ProviderOrderID != "SH-40208776515" {
		t.Errorf("unexpected shipment id %q", event.ProviderOrderID)
	}
	if event.TrackingURL != "https://track.terminal.africa/SH-40208776515" {
		t.Errorf("unexpected tracking url %q", event.TrackingURL)
	}
	if got := CanonicalStatus(TerminalAfrica, "in-transit"); got != "in_transit" {
		t.Errorf("in-transit should map to in_transit, got %q", got)
	}
}

func TestParseRejectsMissingShipmentReference(t *testing.T) {
	if _, err := Parse(Shipbubble, []byte(`{"event":"shipment.status.changed","status":"pending"}`)); err == nil {
		t.Error("expected shipbubble payload without order_id to fail")
	}
	if _, err := Parse(TerminalAfrica, []byte(`{"event":"shipment.updated","data":{"status":"pending"}}`)); err == nil {
		t.Error("expected terminal africa payload without shipment_id to fail")
	}
	if _, err := Parse("unknown", []byte(`{}`)); err == nil {
		t.Error("expected an unsupported provider to fail")
	}
}

func TestVerifyAcceptsProviderSignature(t *testing.T) {
	body := []byte(`{"event":"shipment.status.changed","order_id":"SB-1","status":"pending"}`)

	if err := Verify(Shipbubble, body, sign(testSecret, body), testSecret); err != nil {
		t.Errorf("expected the signature to verify: %v", err)
	}
	// A prefixed signature, as some proxies forward it, still verifies.
	if err := Verify(Shipbubble, body, "sha512="+sign(testSecret, body), testSecret); err != nil {
		t.Errorf("expected the prefixed signature to verify: %v", err)
	}
}

func TestVerifyAcceptsCompactFormOfReformattedBody(t *testing.T) {
	// Terminal Africa signs the JSON-serialised body. A body that arrives with
	// different whitespace must still verify against the compact form.
	compact := []byte(`{"event":"shipment.updated","data":{"shipment_id":"SH-1","status":"in-transit"}}`)
	spaced := []byte("{\n  \"event\": \"shipment.updated\",\n  \"data\": {\n    \"shipment_id\": \"SH-1\",\n    \"status\": \"in-transit\"\n  }\n}")

	if err := Verify(TerminalAfrica, spaced, sign(testSecret, compact), testSecret); err != nil {
		t.Errorf("expected the compact-form signature to verify: %v", err)
	}
}

func TestVerifyRejectsWrongSecretOrMissingSignature(t *testing.T) {
	body := []byte(`{"event":"shipment.status.changed","order_id":"SB-1","status":"pending"}`)

	if err := Verify(Shipbubble, body, sign("other-secret", body), testSecret); err == nil {
		t.Error("expected a signature from another secret to fail")
	}
	if err := Verify(Shipbubble, body, "", testSecret); err == nil {
		t.Error("expected a missing signature to fail")
	}
	if err := Verify(Shipbubble, body, sign(testSecret, body), ""); err == nil {
		t.Error("expected a missing secret to fail")
	}
}
