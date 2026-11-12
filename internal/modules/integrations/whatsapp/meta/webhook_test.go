package meta

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestValidateSignature(t *testing.T) {
	body := []byte(`{"object":"whatsapp_business_account"}`)
	secret := "app-secret"

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	valid := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !ValidateSignature(body, valid, secret) {
		t.Fatal("expected a valid signature to be accepted")
	}
	if ValidateSignature(body, valid, "wrong-secret") {
		t.Fatal("expected a signature from another secret to be rejected")
	}
	if ValidateSignature([]byte(`{"object":"tampered"}`), valid, secret) {
		t.Fatal("expected a tampered body to be rejected")
	}
	if ValidateSignature(body, "sha1=abc", secret) {
		t.Fatal("expected a non-sha256 header to be rejected")
	}
	if ValidateSignature(body, valid, "") {
		t.Fatal("expected an unconfigured app secret to reject everything")
	}
}

func TestVerifyChallenge(t *testing.T) {
	if !VerifyChallenge("subscribe", "verify-me", "verify-me", "12345") {
		t.Fatal("expected the handshake to pass")
	}
	if VerifyChallenge("subscribe", "wrong", "verify-me", "12345") {
		t.Fatal("expected a mismatched token to fail")
	}
	if VerifyChallenge("unsubscribe", "verify-me", "verify-me", "12345") {
		t.Fatal("expected a non-subscribe mode to fail")
	}
	if VerifyChallenge("subscribe", "verify-me", "verify-me", "") {
		t.Fatal("expected a missing challenge to fail")
	}
}

const inboundPayload = `{
  "object": "whatsapp_business_account",
  "entry": [{
    "id": "102290129340398",
    "changes": [{
      "field": "messages",
      "value": {
        "messaging_product": "whatsapp",
        "metadata": {"display_phone_number": "15550100000", "phone_number_id": "123456"},
        "contacts": [{"profile": {"name": "Ada"}, "wa_id": "2348012345678"}],
        "messages": [{
          "from": "2348012345678",
          "id": "wamid.INBOUND1",
          "timestamp": "1700000000",
          "type": "image",
          "image": {"id": "media-1", "mime_type": "image/jpeg", "caption": "Is this available?"}
        }],
        "statuses": [{
          "id": "wamid.OUTBOUND1",
          "status": "delivered",
          "timestamp": "1700000001",
          "recipient_id": "2348012345678"
        }]
      }
    }]
  }]
}`

func TestParsePayload(t *testing.T) {
	payload, err := ParsePayload([]byte(inboundPayload))
	if err != nil {
		t.Fatalf("ParsePayload returned error: %v", err)
	}
	if len(payload.Entry) != 1 || len(payload.Entry[0].Changes) != 1 {
		t.Fatalf("unexpected payload shape: %+v", payload)
	}

	value := payload.Entry[0].Changes[0].Value
	if value.Metadata.PhoneNumberID != "123456" {
		t.Errorf("unexpected phone number id %q", value.Metadata.PhoneNumberID)
	}
	if len(value.Messages) != 1 {
		t.Fatalf("expected one message, got %d", len(value.Messages))
	}

	message := value.Messages[0]
	if message.Body() != "Is this available?" {
		t.Errorf("expected the caption as body, got %q", message.Body())
	}

	mediaID, mediaType, caption, ok := message.MediaAttachment()
	if !ok {
		t.Fatal("expected a media attachment")
	}
	if mediaID != "media-1" || mediaType != "image" || caption != "Is this available?" {
		t.Errorf("unexpected media attachment: %q %q %q", mediaID, mediaType, caption)
	}

	if len(value.Statuses) != 1 || value.Statuses[0].Status != "delivered" {
		t.Errorf("unexpected statuses: %+v", value.Statuses)
	}
}

func TestMessageBodyVariants(t *testing.T) {
	cases := []struct {
		name    string
		message Message
		want    string
	}{
		{
			name:    "text",
			message: Message{Type: "text", Text: &TextBody{Body: "Hi"}},
			want:    "Hi",
		},
		{
			name:    "quick reply button",
			message: Message{Type: "button", Button: &ButtonBody{Text: "Yes please"}},
			want:    "Yes please",
		},
		{
			name:    "list reply",
			message: Message{Type: "interactive", Interactive: &Interactive{ListReply: &InteractiveID{Title: "Large"}}},
			want:    "Large",
		},
		{
			name:    "location with name",
			message: Message{Type: "location", Location: &LocationBody{Name: "Shop", Address: "12 Marina"}},
			want:    "Shop - 12 Marina",
		},
		{
			name:    "reaction is ignored",
			message: Message{Type: "reaction", Reaction: &ReactionBody{Emoji: "👍"}},
			want:    "",
		},
		{
			name:    "image without caption keeps a placeholder",
			message: Message{Type: "image", Image: &MediaBody{ID: "m1"}},
			want:    "[image]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.message.Body(); got != tc.want {
				t.Errorf("expected %q, got %q", tc.want, got)
			}
		})
	}
}

func TestNormalizeRecipient(t *testing.T) {
	if got := NormalizeRecipient("+234 801-234 5678"); got != "2348012345678" {
		t.Errorf("unexpected digits %q", got)
	}
	if got := NormalizePhone("whatsapp:2348012345678"); got != "+2348012345678" {
		t.Errorf("unexpected e164 %q", got)
	}
}
