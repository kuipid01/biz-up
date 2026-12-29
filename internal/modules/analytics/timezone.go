package analytics

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

var countryDefaultTimezones = map[string]string{
	"NG": "Africa/Lagos",
	"GH": "Africa/Accra",
	"KE": "Africa/Nairobi",
	"ZA": "Africa/Johannesburg",
	"TZ": "Africa/Dar_es_Salaam",
	"UG": "Africa/Kampala",
	"RW": "Africa/Kigali",
	"ZM": "Africa/Lusaka",
	"BW": "Africa/Gaborone",
	"MU": "Indian/Mauritius",
	"US": "America/New_York",
	"GB": "Europe/London",
}

// ResolveTimezone picks the business's configured IANA timezone from metadata
// (`metadata.timezone`) or falls back deterministically to the country's main
// timezone, and finally UTC if unknown.
func ResolveTimezone(metadataJSON []byte, countryCode string) (string, *time.Location) {
	if len(metadataJSON) > 0 {
		var meta map[string]any
		if json.Unmarshal(metadataJSON, &meta) == nil {
			if raw, ok := meta["timezone"].(string); ok {
				if tz := strings.TrimSpace(raw); tz != "" {
					if loc, err := time.LoadLocation(tz); err == nil {
						return tz, loc
					}
				}
			}
		}
	}
	if tz, ok := countryDefaultTimezones[strings.ToUpper(strings.TrimSpace(countryCode))]; ok {
		if loc, err := time.LoadLocation(tz); err == nil {
			return tz, loc
		}
	}
	return "UTC", time.UTC
}

// PeriodWindow describes the current and previous comparison windows in both
// local calendar dates and exact UTC instants.
type PeriodWindow struct {
	RangeKey     string
	Granularity  string // day | week | month | quarter | year
	Timezone     string
	Location     *time.Location
	StartUTC     time.Time
	EndUTC       time.Time
	PrevStartUTC time.Time
	PrevEndUTC   time.Time
	LocalStart   time.Time // midnight in business timezone
	LocalEnd     time.Time // exclusive midnight in business timezone
	Days         int
}

// ResolvePeriodWindow parses range presets (`today`, `7d`, `30d`, `90d`, `month`,
// `quarter`, `year`, `custom`) and optional `from`/`to` YYYY-MM-DD dates in the
// business's local timezone.
func ResolvePeriodWindow(rangeKey, fromStr, toStr, granularity, tzName string, loc *time.Location, now time.Time) (PeriodWindow, error) {
	if loc == nil {
		loc = time.UTC
		tzName = "UTC"
	}
	nowLocal := now.In(loc)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	tomorrowStart := todayStart.AddDate(0, 0, 1)

	rk := strings.ToLower(strings.TrimSpace(rangeKey))
	if rk == "" {
		rk = "30d"
	}

	var startLocal, endLocal time.Time
	switch rk {
	case "today", "daily", "day":
		rk = "today"
		startLocal = todayStart
		endLocal = tomorrowStart
	case "7d", "week", "weekly":
		rk = "7d"
		startLocal = todayStart.AddDate(0, 0, -6)
		endLocal = tomorrowStart
	case "30d":
		startLocal = todayStart.AddDate(0, 0, -29)
		endLocal = tomorrowStart
	case "90d":
		startLocal = todayStart.AddDate(0, 0, -89)
		endLocal = tomorrowStart
	case "month", "monthly":
		rk = "month"
		startLocal = time.Date(nowLocal.Year(), nowLocal.Month(), 1, 0, 0, 0, 0, loc)
		endLocal = tomorrowStart
	case "last_month":
		rk = "last_month"
		thisMonthStart := time.Date(nowLocal.Year(), nowLocal.Month(), 1, 0, 0, 0, 0, loc)
		startLocal = thisMonthStart.AddDate(0, -1, 0)
		endLocal = thisMonthStart
	case "quarter", "quarterly":
		rk = "quarter"
		qMonth := ((int(nowLocal.Month())-1)/3)*3 + 1
		startLocal = time.Date(nowLocal.Year(), time.Month(qMonth), 1, 0, 0, 0, 0, loc)
		endLocal = tomorrowStart
	case "year", "yearly", "ytd":
		rk = "year"
		startLocal = time.Date(nowLocal.Year(), time.January, 1, 0, 0, 0, 0, loc)
		endLocal = tomorrowStart
	case "custom":
		if strings.TrimSpace(fromStr) == "" || strings.TrimSpace(toStr) == "" {
			return PeriodWindow{}, fmt.Errorf("from and to dates (YYYY-MM-DD) are required for custom range")
		}
		parsedFrom, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(fromStr), loc)
		if err != nil {
			return PeriodWindow{}, fmt.Errorf("invalid from date %q (expected YYYY-MM-DD)", fromStr)
		}
		parsedTo, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(toStr), loc)
		if err != nil {
			return PeriodWindow{}, fmt.Errorf("invalid to date %q (expected YYYY-MM-DD)", toStr)
		}
		if parsedTo.Before(parsedFrom) {
			return PeriodWindow{}, fmt.Errorf("to date must be on or after from date")
		}
		if parsedTo.Sub(parsedFrom) > 731*24*time.Hour {
			return PeriodWindow{}, fmt.Errorf("custom date range cannot exceed 2 years")
		}
		startLocal = parsedFrom
		endLocal = parsedTo.AddDate(0, 0, 1)
	default:
		return PeriodWindow{}, fmt.Errorf("unsupported range %q", rangeKey)
	}

	days := int(endLocal.Sub(startLocal).Hours() / 24)
	if days < 1 {
		days = 1
	}

	// Previous period matches the exact calendar/day span immediately prior.
	var prevStartLocal, prevEndLocal time.Time
	switch rk {
	case "month":
		prevStartLocal = startLocal.AddDate(0, -1, 0)
		// Compare month-to-date fairly against same elapsed days of previous month, or full month if end is month boundary.
		prevEndLocal = prevStartLocal.AddDate(0, 0, days)
		nextMonthStart := startLocal
		if prevEndLocal.After(nextMonthStart) {
			prevEndLocal = nextMonthStart
		}
	case "last_month":
		prevStartLocal = startLocal.AddDate(0, -1, 0)
		prevEndLocal = startLocal
	case "quarter":
		prevStartLocal = startLocal.AddDate(0, -3, 0)
		prevEndLocal = prevStartLocal.AddDate(0, 0, days)
		if prevEndLocal.After(startLocal) {
			prevEndLocal = startLocal
		}
	case "year":
		prevStartLocal = startLocal.AddDate(-1, 0, 0)
		prevEndLocal = prevStartLocal.AddDate(0, 0, days)
		if prevEndLocal.After(startLocal) {
			prevEndLocal = startLocal
		}
	default:
		prevEndLocal = startLocal
		prevStartLocal = startLocal.AddDate(0, 0, -days)
	}

	gran := strings.ToLower(strings.TrimSpace(granularity))
	switch gran {
	case "day", "week", "month", "quarter", "year":
	case "":
		switch {
		case days <= 45:
			gran = "day"
		case days <= 180:
			gran = "week"
		default:
			gran = "month"
		}
	default:
		return PeriodWindow{}, fmt.Errorf("unsupported granularity %q", granularity)
	}

	return PeriodWindow{
		RangeKey:     rk,
		Granularity:  gran,
		Timezone:     tzName,
		Location:     loc,
		StartUTC:     startLocal.UTC(),
		EndUTC:       endLocal.UTC(),
		PrevStartUTC: prevStartLocal.UTC(),
		PrevEndUTC:   prevEndLocal.UTC(),
		LocalStart:   startLocal,
		LocalEnd:     endLocal,
		Days:         days,
	}, nil
}

// ResolveRecapPeriod resolves a specific `month` (`2026-11`), `quarter` (`2026-Q4`),
// or `year` (`2026`) calendar period in the business's local timezone.
func ResolveRecapPeriod(periodType, periodKey, tzName string, loc *time.Location) (PeriodWindow, error) {
	if loc == nil {
		loc = time.UTC
		tzName = "UTC"
	}
	pt := strings.ToLower(strings.TrimSpace(periodType))
	pk := strings.TrimSpace(periodKey)

	var startLocal, endLocal, prevStartLocal, prevEndLocal time.Time
	var gran string

	switch pt {
	case "month":
		parsed, err := time.ParseInLocation("2006-01", pk, loc)
		if err != nil {
			return PeriodWindow{}, fmt.Errorf("month period_key must be YYYY-MM")
		}
		startLocal = time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, loc)
		endLocal = startLocal.AddDate(0, 1, 0)
		prevStartLocal = startLocal.AddDate(0, -1, 0)
		prevEndLocal = startLocal
		gran = "day"
	case "quarter":
		var year, quarter int
		if _, err := fmt.Sscanf(strings.ToUpper(pk), "%d-Q%d", &year, &quarter); err != nil || quarter < 1 || quarter > 4 {
			return PeriodWindow{}, fmt.Errorf("quarter period_key must be YYYY-Q1..Q4")
		}
		startMonth := time.Month((quarter-1)*3 + 1)
		startLocal = time.Date(year, startMonth, 1, 0, 0, 0, 0, loc)
		endLocal = startLocal.AddDate(0, 3, 0)
		prevStartLocal = startLocal.AddDate(0, -3, 0)
		prevEndLocal = startLocal
		gran = "week"
	case "year":
		var year int
		if _, err := fmt.Sscanf(pk, "%d", &year); err != nil || year < 2000 || year > 2100 {
			return PeriodWindow{}, fmt.Errorf("year period_key must be YYYY")
		}
		startLocal = time.Date(year, time.January, 1, 0, 0, 0, 0, loc)
		endLocal = startLocal.AddDate(1, 0, 0)
		prevStartLocal = startLocal.AddDate(-1, 0, 0)
		prevEndLocal = startLocal
		gran = "month"
	default:
		return PeriodWindow{}, fmt.Errorf("period_type must be month, quarter, or year")
	}

	days := int(endLocal.Sub(startLocal).Hours() / 24)
	return PeriodWindow{
		RangeKey:     pt + ":" + pk,
		Granularity:  gran,
		Timezone:     tzName,
		Location:     loc,
		StartUTC:     startLocal.UTC(),
		EndUTC:       endLocal.UTC(),
		PrevStartUTC: prevStartLocal.UTC(),
		PrevEndUTC:   prevEndLocal.UTC(),
		LocalStart:   startLocal,
		LocalEnd:     endLocal,
		Days:         days,
	}, nil
}
