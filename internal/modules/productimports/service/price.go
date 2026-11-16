package service

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// currencyMinorUnitExponent returns how many decimal places the currency uses.
// Most currencies use two, but zero- and three-decimal currencies are common
// enough that treating every price as cents would be wrong.
func currencyMinorUnitExponent(currency string) int {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "BIF", "CLP", "DJF", "GNF", "ISK", "JPY", "KMF", "KRW", "PYG",
		"RWF", "UGX", "UYI", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3
	case "CLF":
		return 4
	default:
		return 2
	}
}

// parsePriceToMinorUnits accepts formatted major-unit amounts such as
// "12,500.00", "₦12,500", or "USD 12.50" and converts them to minor units.
// A plain number without decimal or grouping separators is already treated as
// minor units, preserving the existing import format.
func parsePriceToMinorUnits(raw string, exponent int) (int64, error) {
	if exponent < 0 {
		exponent = 2
	}
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, fmt.Errorf("price is required")
	}

	var cleaned strings.Builder
	var letters strings.Builder
	formatted := false
	for _, char := range text {
		switch {
		case unicode.IsDigit(char):
			cleaned.WriteRune(char)
		case char == '.':
			cleaned.WriteRune(char)
		case char == ',' || char == '\'' || unicode.IsSpace(char):
			formatted = true
		case unicode.Is(unicode.Sc, char):
			formatted = true
		case unicode.IsLetter(char):
			letters.WriteRune(char)
			formatted = true
		case char == '+':
			continue
		default:
			return 0, fmt.Errorf("unsupported character %q", char)
		}
	}
	if letters.Len() > 0 && (letters.Len() < 2 || letters.Len() > 3) {
		return 0, fmt.Errorf("unsupported currency code %q", letters.String())
	}

	amount := cleaned.String()
	if amount == "" {
		return 0, fmt.Errorf("price must contain a number")
	}
	if strings.Count(amount, ".") > 1 {
		return 0, fmt.Errorf("price has more than one decimal point")
	}
	parts := strings.SplitN(amount, ".", 2)
	whole := parts[0]
	hasDecimal := len(parts) == 2
	fractionText := ""
	if hasDecimal {
		fractionText = parts[1]
		if fractionText == "" {
			return 0, fmt.Errorf("price has no digits after the decimal point")
		}
	}
	if whole == "" {
		whole = "0"
	}

	if exponent == 0 {
		if hasDecimal {
			for _, digit := range fractionText {
				if digit != '0' {
					return 0, fmt.Errorf("currency does not support decimal places")
				}
			}
		}
	} else if len(fractionText) > exponent {
		for _, digit := range fractionText[exponent:] {
			if digit != '0' {
				return 0, fmt.Errorf("currency supports at most %d decimal places", exponent)
			}
		}
		fractionText = fractionText[:exponent]
	}
	for len(fractionText) < exponent {
		fractionText += "0"
	}

	if !hasDecimal && !formatted {
		// Existing imports use whole minor units in this column. Preserve that
		// meaning so a file containing "100000" still becomes ₦1,000.00.
		minor, err := strconv.ParseInt(amount, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("price is too large")
		}
		return minor, nil
	}

	major, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("price is too large")
	}
	fraction := int64(0)
	if fractionText != "" {
		fraction, err = strconv.ParseInt(fractionText, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid decimal amount")
		}
	}
	scale := int64(1)
	for index := 0; index < exponent; index++ {
		scale *= 10
	}
	if major > (math.MaxInt64-fraction)/scale {
		return 0, fmt.Errorf("price is too large")
	}
	return major*scale + fraction, nil
}
