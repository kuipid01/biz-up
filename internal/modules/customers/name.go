package customers

import "strings"

// DisplayName returns the customer's human-readable name, trimmed. Placeholder
// names (the phone number stored as the first name) are returned as-is; use
// HasRealName to tell a placeholder from a real name.
func (c *Customer) DisplayName() string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.FirstName + " " + c.LastName)
}

// CustomerPhoneString returns the trimmed phone number, or "" when absent.
func (c *Customer) CustomerPhoneString() string {
	if c == nil || c.Phone == nil {
		return ""
	}
	return strings.TrimSpace(*c.Phone)
}

// HasRealName reports whether the customer carries a real person's name.
// FindOrCreateByPhone stores the phone number as the first name for a new
// WhatsApp customer, so a name equal to the phone (or empty) is a placeholder
// the buyer still has to give us.
func (c *Customer) HasRealName() bool {
	if c == nil {
		return false
	}
	first := strings.TrimSpace(c.FirstName)
	last := strings.TrimSpace(c.LastName)
	if first == "" {
		return false
	}
	if c.Phone != nil {
		phone := strings.TrimSpace(*c.Phone)
		if phone != "" && first == phone && last == "" {
			return false
		}
	}
	// A phone number used as the first name is never a person's name, even if
	// the phone column is missing.
	if isPhoneLike(first) && last == "" {
		return false
	}
	return true
}

// IsPlaceholderName reports whether name is the phone-as-first-name placeholder
// (or empty), so a collected name can be checked provider-neutrally.
func IsPlaceholderName(name, phone string) bool {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return true
	}
	if phone != "" && clean == strings.TrimSpace(phone) {
		return true
	}
	return isPhoneLike(clean)
}

// isPhoneLike reports whether value looks like a phone number rather than a
// name: mostly digits, plus signs, spaces and dashes, with at least 7 digits.
func isPhoneLike(value string) bool {
	digits := 0
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' || r == ' ' || r == '-' || r == '(' || r == ')':
			// allowed phone punctuation
		default:
			return false
		}
	}
	return digits >= 7
}

// SplitName splits a collected full name into first and last parts. Extra
// words stay with the last name; the result is capped at the column widths.
func SplitName(full string) (first, last string) {
	parts := strings.Fields(strings.TrimSpace(full))
	if len(parts) == 0 {
		return "", ""
	}
	first = capNamePart(parts[0])
	if len(parts) > 1 {
		last = capNamePart(strings.Join(parts[1:], " "))
	}
	return first, last
}

// capNamePart truncates a name part to the 100-character column width.
func capNamePart(value string) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > 100 {
		runes = runes[:100]
	}
	return string(runes)
}
