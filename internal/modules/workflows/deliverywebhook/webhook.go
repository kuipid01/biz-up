// Package deliverywebhook parses and authenticates carrier status callbacks.
// It is deliberately free of HTTP and database code so the provider-specific
// wire formats can be tested on their own.
package deliverywebhook

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	Shipbubble     = "shipbubble"
	TerminalAfrica = "terminal_africa"
)

// Event is the part of a carrier callback Biztika acts on.
type Event struct {
	ProviderOrderID string
	Status          string
	TrackingNumber  string
	TrackingURL     string
}

// Supported reports whether a carrier slug has a webhook parser.
func Supported(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case Shipbubble, TerminalAfrica:
		return true
	default:
		return false
	}
}

// Parse reads a carrier callback. Both carriers use an {event, data} style
// envelope but keep the shipment reference in different places.
func Parse(provider string, raw []byte) (Event, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case Shipbubble:
		return parseShipbubble(raw)
	case TerminalAfrica:
		return parseTerminalAfrica(raw)
	default:
		return Event{}, fmt.Errorf("no delivery webhook is supported for %q", provider)
	}
}

func parseShipbubble(raw []byte) (Event, error) {
	var payload struct {
		Event       string `json:"event"`
		OrderID     string `json:"order_id"`
		Status      string `json:"status"`
		TrackingURL string `json:"tracking_url"`
		Courier     struct {
			TrackingCode string `json:"tracking_code"`
			TrackingURL  string `json:"tracking_url"`
		} `json:"courier"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Event{}, fmt.Errorf("decode shipbubble webhook: %w", err)
	}
	orderID := strings.TrimSpace(payload.OrderID)
	if orderID == "" {
		return Event{}, fmt.Errorf("shipbubble webhook has no order_id")
	}
	return Event{
		ProviderOrderID: orderID,
		Status:          strings.TrimSpace(payload.Status),
		TrackingNumber:  strings.TrimSpace(payload.Courier.TrackingCode),
		TrackingURL:     firstNonEmpty(payload.Courier.TrackingURL, payload.TrackingURL),
	}, nil
}

func parseTerminalAfrica(raw []byte) (Event, error) {
	var payload struct {
		Event string `json:"event"`
		Data  struct {
			ShipmentID     string `json:"shipment_id"`
			Status         string `json:"status"`
			TrackingNumber string `json:"tracking_number"`
			Extras         struct {
				TrackingNumber string `json:"tracking_number"`
				TrackingURL    string `json:"tracking_url"`
			} `json:"extras"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Event{}, fmt.Errorf("decode terminal africa webhook: %w", err)
	}
	shipmentID := strings.TrimSpace(payload.Data.ShipmentID)
	if shipmentID == "" {
		return Event{}, fmt.Errorf("terminal africa webhook has no data.shipment_id")
	}
	return Event{
		ProviderOrderID: shipmentID,
		Status:          strings.TrimSpace(payload.Data.Status),
		TrackingNumber:  firstNonEmpty(payload.Data.Extras.TrackingNumber, payload.Data.TrackingNumber),
		TrackingURL:     strings.TrimSpace(payload.Data.Extras.TrackingURL),
	}, nil
}

// Verify checks the provider signature over the raw request body. Both
// carriers sign with HMAC-SHA512 and their API secret. Shipbubble uses the
// x-ship-signature header and Terminal Africa X-Terminal-Signature; Terminal
// Africa hashes the JSON-serialised body, so a compact re-encoding is accepted
// when a proxy has preserved only the parsed payload.
func Verify(provider string, raw []byte, signature, secret string) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("webhook secret is not configured for %s", provider)
	}
	signature = normalizeSignature(signature)
	if signature == "" {
		return fmt.Errorf("missing %s webhook signature", provider)
	}
	if signatureMatches(secret, raw, signature) {
		return nil
	}
	if compact, err := compactJSON(raw); err == nil && !bytes.Equal(compact, raw) {
		if signatureMatches(secret, compact, signature) {
			return nil
		}
	}
	return fmt.Errorf("%s webhook signature does not match", provider)
}

func normalizeSignature(signature string) string {
	signature = strings.TrimSpace(signature)
	for _, prefix := range []string{"sha512=", "sha512-"} {
		if strings.HasPrefix(strings.ToLower(signature), prefix) {
			return strings.TrimSpace(signature[len(prefix):])
		}
	}
	return signature
}

func signatureMatches(secret string, body []byte, signature string) bool {
	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(expected), []byte(strings.ToLower(signature))) == 1
}

// compactJSON removes insignificant whitespace while preserving the document's
// key order, so a signature made over the serialised body still matches after
// a proxy has reformatted it. Re-encoding through a map would reorder keys.
func compactJSON(raw []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var buffer bytes.Buffer
	if err := writeCompactValue(decoder, &buffer); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeCompactValue(decoder *json.Decoder, buffer *bytes.Buffer) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch typed := token.(type) {
	case json.Delim:
		switch typed {
		case '{':
			buffer.WriteByte('{')
			first := true
			for decoder.More() {
				if !first {
					buffer.WriteByte(',')
				}
				first = false
				keyToken, err := decoder.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok {
					return fmt.Errorf("unexpected object key in webhook body")
				}
				encoded, err := encodeJSONString(key)
				if err != nil {
					return err
				}
				buffer.Write(encoded)
				buffer.WriteByte(':')
				if err := writeCompactValue(decoder, buffer); err != nil {
					return err
				}
			}
			if _, err := decoder.Token(); err != nil {
				return err
			}
			buffer.WriteByte('}')
		case '[':
			buffer.WriteByte('[')
			first := true
			for decoder.More() {
				if !first {
					buffer.WriteByte(',')
				}
				first = false
				if err := writeCompactValue(decoder, buffer); err != nil {
					return err
				}
			}
			if _, err := decoder.Token(); err != nil {
				return err
			}
			buffer.WriteByte(']')
		}
	case string:
		encoded, err := encodeJSONString(typed)
		if err != nil {
			return err
		}
		buffer.Write(encoded)
	case json.Number:
		buffer.WriteString(typed.String())
	case bool:
		if typed {
			buffer.WriteString("true")
		} else {
			buffer.WriteString("false")
		}
	case nil:
		buffer.WriteString("null")
	}
	return nil
}

// encodeJSONString matches JSON.stringify, which does not escape <, > and &.
func encodeJSONString(value string) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

// CanonicalStatus normalises a carrier status to the vocabulary Biztika stores.
// Unknown values are kept (lowercased, dashes folded) so nothing is silently
// dropped.
func CanonicalStatus(provider, status string) string {
	normalised := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(status)), "-", "_")
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case Shipbubble:
		switch normalised {
		case "completed":
			return "delivered"
		case "pending", "confirmed", "picked_up", "in_transit", "cancelled":
			return normalised
		}
	case TerminalAfrica:
		switch normalised {
		case "pending", "confirmed", "in_transit", "delivered", "returned", "cancelled":
			return normalised
		}
	}
	return normalised
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
