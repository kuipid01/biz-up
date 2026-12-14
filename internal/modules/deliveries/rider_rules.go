package deliveries

import (
	"fmt"
	"math"
	"strings"
)

// Payout rules say how the store pays a rider for one delivery. The payout is
// separate from the fee the customer pays.
const (
	PayoutFlat  = "flat"
	PayoutPerKM = "per_km"
	PayoutAsk   = "ask"
)

// NormalizePayoutRule validates the payout choice and returns the numbers to
// store. "Ask" keeps both numbers at zero because the store sets the payout for
// each delivery.
func NormalizePayoutRule(rule string, flatMinor, perKMMinor int64) (string, int64, int64, error) {
	normalized := strings.ToLower(strings.TrimSpace(rule))
	switch normalized {
	case "", PayoutFlat:
		normalized = PayoutFlat
	case PayoutPerKM, PayoutAsk:
	default:
		return "", 0, 0, fmt.Errorf("payout rule must be flat, per_km or ask")
	}
	if flatMinor < 0 || perKMMinor < 0 {
		return "", 0, 0, fmt.Errorf("payout amounts cannot be negative")
	}
	if normalized == PayoutFlat && perKMMinor != 0 {
		perKMMinor = 0
	}
	if normalized == PayoutPerKM && flatMinor != 0 {
		flatMinor = 0
	}
	if normalized == PayoutAsk {
		flatMinor, perKMMinor = 0, 0
	}
	return normalized, flatMinor, perKMMinor, nil
}

// RiderPayout returns the payout for one delivery. It never guesses: an "ask"
// rule returns zero, and the store sets the amount before settling.
func RiderPayout(rule string, flatMinor, perKMMinor int64, distanceKM float64) int64 {
	switch rule {
	case PayoutPerKM:
		if distanceKM <= 0 {
			return 0
		}
		return int64(math.Round(distanceKM * float64(perKMMinor)))
	case PayoutAsk:
		return 0
	default:
		return flatMinor
	}
}

// RiderCommand is the small set of words and taps the rider chat understands.
type RiderCommand string

const (
	RiderCommandVerify    RiderCommand = "verify"
	RiderCommandAvailable RiderCommand = "available"
	RiderCommandOffline   RiderCommand = "offline"
	RiderCommandHelp      RiderCommand = "help"
	// The three ping replies. They arrive as the button title from the approved
	// contact-rider template, or as the button id "rd:<delivery>:<reply>".
	RiderCommandOnMyWay    RiderCommand = "on_my_way"
	RiderCommandDelayed    RiderCommand = "delayed_10"
	RiderCommandCannotMake RiderCommand = "cannot_make_it"
	RiderCommandUnknown    RiderCommand = ""
)

// ParseRiderCommand maps a button tap or a short reply to one known command. It
// accepts the button title and the button id so a WhatsApp title change does not
// break the flow.
func ParseRiderCommand(text string) RiderCommand {
	clean := strings.ToLower(strings.TrimSpace(text))
	clean = strings.Trim(clean, " .!,")
	if clean == "" {
		return RiderCommandUnknown
	}
	// Button ids look like "rider:available" or "rider:verify:<business id>".
	if strings.HasPrefix(clean, "rider:") {
		parts := strings.SplitN(clean, ":", 3)
		if len(parts) > 1 {
			switch parts[1] {
			case "verify":
				return RiderCommandVerify
			case "available":
				return RiderCommandAvailable
			case "offline":
				return RiderCommandOffline
			}
		}
	}
	// Ping buttons carry the delivery id: "rd:<delivery id>:on_my_way".
	if strings.HasPrefix(clean, "rd:") {
		parts := strings.Split(clean, ":")
		if len(parts) == 3 {
			return pingReplyCommand(parts[2])
		}
	}
	switch {
	case clean == "yes" || clean == "yes, i am" || clean == "i am" ||
		strings.HasPrefix(clean, "yes i am") || strings.HasPrefix(clean, "yes, i am") ||
		clean == "rider_verify":
		return RiderCommandVerify
	case clean == "available" || clean == "online" || clean == "i am available":
		return RiderCommandAvailable
	case clean == "offline" || clean == "unavailable" || clean == "not available":
		return RiderCommandOffline
	case clean == "help" || clean == "menu" || clean == "status":
		return RiderCommandHelp
	}
	// The template buttons arrive as their visible titles.
	return pingReplyCommand(clean)
}

// pingReplyCommand maps the three contact-rider button titles to a command. The
// titles are matched loosely so a template wording change still works.
func pingReplyCommand(value string) RiderCommand {
	switch {
	case value == "on_my_way" || value == "on my way" || strings.HasPrefix(value, "on my way"):
		return RiderCommandOnMyWay
	case value == "delayed_10" || value == "delayed 10 min" || value == "delayed" || strings.HasPrefix(value, "delayed"):
		return RiderCommandDelayed
	case value == "cannot_make_it" || value == "cannot make it" || strings.HasPrefix(value, "cannot make"):
		return RiderCommandCannotMake
	}
	return RiderCommandUnknown
}

// RiderInviteText is the opt-in message. It names the rider and the store so the
// rider knows exactly what they agree to.
func RiderInviteText(riderName, businessName string) string {
	riderName = strings.TrimSpace(riderName)
	if riderName == "" {
		riderName = "there"
	}
	businessName = strings.TrimSpace(businessName)
	if businessName == "" {
		businessName = "this store"
	}
	return fmt.Sprintf(
		"Hi %s. %s wants to send delivery jobs to this WhatsApp number.\n\nTap the button to accept. We only send you jobs after you accept.",
		riderName, businessName,
	)
}
