package observability

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// SensitiveData decisions live in one place so every module masks the same
// way. Values are masked, never dropped silently, and secrets are replaced
// outright.

const redacted = "[REDACTED]"

var (
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	phonePattern = regexp.MustCompile(`\+?[0-9][0-9\s\-()]{6,}[0-9]`)
)

// MaskPhone keeps enough of a phone number to identify the recipient while
// hiding the rest: +2348012345678 -> +234*******678.
func MaskPhone(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 6 {
		return strings.Repeat("*", len(trimmed))
	}
	prefix := 4
	if !strings.HasPrefix(trimmed, "+") {
		prefix = 2
	}
	if prefix > len(trimmed)-4 {
		prefix = len(trimmed) / 3
	}
	suffix := 3
	masked := len(trimmed) - prefix - suffix
	if masked < 3 {
		masked = 3
	}
	return trimmed[:prefix] + strings.Repeat("*", masked) + trimmed[len(trimmed)-suffix:]
}

// MaskEmail keeps the first character and the domain: ada@example.com ->
// a***@example.com.
func MaskEmail(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	at := strings.LastIndex(trimmed, "@")
	if at <= 0 {
		return MaskPhone(trimmed)
	}
	local := trimmed[:at]
	domain := trimmed[at+1:]
	if local == "" {
		return "***@" + domain
	}
	return local[:1] + "***@" + domain
}

// MaskRecipient masks either an email or a phone recipient.
func MaskRecipient(value string) string {
	if strings.Contains(value, "@") {
		return MaskEmail(value)
	}
	return MaskPhone(value)
}

// RedactText masks email addresses and phone-like sequences in free text such
// as database error messages, which can echo a conflicting value.
func RedactText(value string) string {
	masked := emailPattern.ReplaceAllStringFunc(value, MaskEmail)
	masked = phonePattern.ReplaceAllStringFunc(masked, MaskPhone)
	return masked
}

// isSecretKey reports keys whose value must never be logged.
func isSecretKey(key string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "-", "_"))
	for _, marker := range []string{
		"password", "passwd", "secret", "token", "authorization",
		"api_key", "apikey", "credential", "private_key", "card_number", "cvv",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

func isPhoneKey(key string) bool {
	normalized := strings.ToLower(key)
	return strings.Contains(normalized, "phone") ||
		strings.Contains(normalized, "whatsapp") ||
		normalized == "recipient" ||
		normalized == "from" ||
		normalized == "to" ||
		strings.Contains(normalized, "msisdn")
}

func isEmailKey(key string) bool {
	return strings.Contains(strings.ToLower(key), "email")
}

// SanitizeValue masks sensitive values recursively. Only maps and slices are
// walked; other values are returned unchanged.
func SanitizeValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return SanitizeMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = SanitizeValue(item)
		}
		return out
	case []string:
		out := make([]string, len(typed))
		for i, item := range typed {
			out[i] = MaskRecipient(item)
		}
		return out
	default:
		return value
	}
}

// SanitizeMap returns a copy with secret keys redacted and contact fields
// masked. It never mutates the caller's map.
func SanitizeMap(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		switch {
		case isSecretKey(key):
			out[key] = redacted
		case isEmailKey(key):
			out[key] = MaskEmail(toText(value))
		case isPhoneKey(key):
			out[key] = MaskRecipient(toText(value))
		default:
			out[key] = SanitizeValue(value)
		}
	}
	return out
}

func toText(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

// RedactJSON is for payloads that are already encoded. Invalid JSON is
// redacted heuristically instead of being logged verbatim.
func RedactJSON(raw []byte) any {
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return RedactText(string(raw))
	}
	return SanitizeValue(decoded)
}

// PayloadForLog applies the active payload policy to an event payload.
// Summaries keep the shape and scalar values but mask sensitive fields; full
// keeps the whole sanitized structure.
func PayloadForLog(payload any) any {
	switch CurrentPayloadPolicy() {
	case PayloadOff:
		return nil
	case PayloadFull:
		return SanitizeValue(payload)
	default:
		return SummarizePayload(payload)
	}
}

// SummarizePayload keeps the keys and primitive values one level deep, which
// is enough to understand an event without dumping large nested records.
func SummarizePayload(payload any) any {
	mapped, ok := payload.(map[string]any)
	if !ok {
		return SanitizeValue(payload)
	}
	out := make(map[string]any, len(mapped))
	for key, value := range mapped {
		switch typed := value.(type) {
		case map[string]any:
			nested := make(map[string]any, len(typed))
			for nestedKey, nestedValue := range typed {
				switch list := nestedValue.(type) {
				case map[string]any:
					nested[nestedKey] = "[nested]"
				case []any:
					nested[nestedKey] = "[list:" + itoa(len(list)) + "]"
				default:
					nested[nestedKey] = sanitizeField(nestedKey, nestedValue)
				}
			}
			out[key] = nested
		case []any:
			out[key] = "[list:" + itoa(len(typed)) + "]"
		default:
			out[key] = sanitizeField(key, value)
		}
	}
	return out
}

func sanitizeField(key string, value any) any {
	switch {
	case isSecretKey(key):
		return redacted
	case isEmailKey(key):
		return MaskEmail(toText(value))
	case isPhoneKey(key):
		return MaskRecipient(toText(value))
	default:
		return value
	}
}

func itoa(value int) string { return strconv.Itoa(value) }
