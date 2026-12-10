package deliveryhub

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// OpenWindow is one opening period on one day, in 24-hour clock time.
type OpenWindow struct {
	Open  string `json:"open"`
	Close string `json:"close"`
}

// WeekHours maps a lower-case day name to its windows. An empty map means the
// store takes orders at any time.
type WeekHours map[string][]OpenWindow

var dayKeys = map[time.Weekday]string{
	time.Sunday:    "sun",
	time.Monday:    "mon",
	time.Tuesday:   "tue",
	time.Wednesday: "wed",
	time.Thursday:  "thu",
	time.Friday:    "fri",
	time.Saturday:  "sat",
}

// ParseHours reads the stored JSON without failing on an unknown shape.
func ParseHours(raw []byte) WeekHours {
	if len(raw) == 0 {
		return nil
	}
	var hours WeekHours
	if err := json.Unmarshal(raw, &hours); err != nil {
		return nil
	}
	clean := WeekHours{}
	for day, windows := range hours {
		key := strings.ToLower(strings.TrimSpace(day))
		if _, ok := dayKeys[time.Sunday]; !ok {
			continue
		}
		var kept []OpenWindow
		for _, window := range windows {
			if _, _, err := parseClock(window.Open); err != nil {
				continue
			}
			if _, _, err := parseClock(window.Close); err != nil {
				continue
			}
			kept = append(kept, window)
		}
		if len(kept) > 0 {
			clean[key] = kept
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return clean
}

// StoreOpen says whether the store takes delivery orders now, and when it next
// opens. A store with no hours is always open.
func StoreOpen(hours WeekHours, now time.Time) (bool, time.Time) {
	if len(hours) == 0 {
		return true, time.Time{}
	}
	minutes := now.Hour()*60 + now.Minute()
	for _, window := range hours[dayKeys[now.Weekday()]] {
		open, _, err := parseClock(window.Open)
		if err != nil {
			continue
		}
		closeMinutes, _, err := parseClock(window.Close)
		if err != nil {
			continue
		}
		if closeMinutes <= open {
			// A window that ends after midnight.
			if minutes >= open || minutes < closeMinutes {
				return true, time.Time{}
			}
			continue
		}
		if minutes >= open && minutes < closeMinutes {
			return true, time.Time{}
		}
	}
	// Walk forward up to eight days for the next opening.
	for add := 0; add <= 8; add++ {
		day := now.AddDate(0, 0, add)
		for _, window := range hours[dayKeys[day.Weekday()]] {
			open, _, err := parseClock(window.Open)
			if err != nil {
				continue
			}
			candidate := time.Date(day.Year(), day.Month(), day.Day(), open/60, open%60, 0, 0, now.Location())
			if candidate.After(now) {
				return false, candidate
			}
		}
	}
	return false, time.Time{}
}

func parseClock(value string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("bad time %q", value)
	}
	var hour, minute int
	if _, err := fmt.Sscanf(parts[0], "%d", &hour); err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &minute); err != nil {
		return 0, 0, err
	}
	if hour < 0 || hour > 24 || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("bad time %q", value)
	}
	return hour * 60, minute, nil
}
