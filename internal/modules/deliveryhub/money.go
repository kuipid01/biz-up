package deliveryhub

import (
	"fmt"
	"math"
	"strings"
)

// RoundToNearest rounds a minor-unit amount to the nearest step, half away from
// zero. A step of zero or less leaves the amount unchanged.
func RoundToNearest(minor, step int64) int64 {
	if step <= 0 {
		return minor
	}
	value := float64(minor) / float64(step)
	rounded := math.Round(value)
	return int64(rounded) * step
}

// FormatMoney renders an amount for a person, for example NGN 250000 becomes
// "₦2,500". Non-naira currencies use their code, so the text stays clear.
func FormatMoney(minor int64, currency string) string {
	sign := ""
	if minor < 0 {
		sign = "-"
		minor = -minor
	}
	whole := minor / 100
	cents := minor % 100
	amount := groupThousands(whole)
	if cents != 0 {
		amount = fmt.Sprintf("%s.%02d", amount, cents)
	}
	code := strings.ToUpper(strings.TrimSpace(currency))
	switch code {
	case "", "NGN":
		return sign + "₦" + amount
	default:
		return sign + code + " " + amount
	}
}

func groupThousands(value int64) string {
	digits := fmt.Sprintf("%d", value)
	var b strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(digit)
	}
	return b.String()
}
