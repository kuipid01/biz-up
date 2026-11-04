package validator

import (
	"fmt"
	"net/mail"
	"strings"
	"unicode"
)

func NormalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || !strings.Contains(value, "@") {
		return "", fmt.Errorf("a valid email address is required")
	}
	return value, nil
}

func ValidatePassword(value string) error {
	if len(value) < 12 {
		return fmt.Errorf("password must be at least 12 characters")
	}
	if len(value) > 72 {
		return fmt.Errorf("password must be no more than 72 bytes")
	}

	var hasUpper, hasLower, hasDigit bool
	for _, character := range value {
		hasUpper = hasUpper || unicode.IsUpper(character)
		hasLower = hasLower || unicode.IsLower(character)
		hasDigit = hasDigit || unicode.IsDigit(character)
	}
	if !hasUpper || !hasLower || !hasDigit {
		return fmt.Errorf("password must include an uppercase letter, a lowercase letter, and a number")
	}
	return nil
}
