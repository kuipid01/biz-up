package deliveryhub

import (
	"encoding/json"
	"fmt"
	"github.com/kuipid01/bizup/internal/database/models"
	"math"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// ValidateZoneViews checks band shapes and overlap. Bands may leave gaps, but
// a gap is reported as a warning, not an error, because the merchant may want
// to refuse some distances.
func ValidateZoneViews(zones []ZoneView) error {
	if len(zones) == 0 {
		return fmt.Errorf("add at least one zone")
	}
	if len(zones) > 50 {
		return fmt.Errorf("a store can have at most 50 zones")
	}
	bands := make([]ZoneView, 0, len(zones))
	drawn := 0
	for i, zone := range zones {
		if zone.FeeMinor < 0 {
			return fmt.Errorf("zone %d fee cannot be negative", i+1)
		}
		if len(zone.Geometry) > 0 && string(zone.Geometry) != "null" && string(zone.Geometry) != "{}" {
			geo, err := parseGeometry(zone.Geometry)
			if err != nil {
				return fmt.Errorf("zone %d has an unreadable area", i+1)
			}
			if err := ValidateGeometry(*geo); err != nil {
				return fmt.Errorf("zone %d: %s", i+1, err)
			}
			drawn++
			continue
		}
		if zone.Kind != "" && zone.Kind != "band" {
			return fmt.Errorf("zone %d has no drawn area", i+1)
		}
		if zone.FromKM < 0 {
			return fmt.Errorf("zone %d starts below zero", i+1)
		}
		if zone.ToKM <= zone.FromKM {
			return fmt.Errorf("zone %d must end after it starts", i+1)
		}
		bands = append(bands, zone)
	}
	if drawn > 0 && len(bands) == 0 {
		return nil
	}
	sorted := append([]ZoneView(nil), bands...)
	if len(sorted) == 0 {
		return nil
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].FromKM < sorted[j].FromKM })
	label := func(zone ZoneView) string {
		if strings.TrimSpace(zone.Name) != "" {
			return zone.Name
		}
		return fmt.Sprintf("%s – %s", formatKMPlain(zone.FromKM), formatKMPlain(zone.ToKM))
	}
	if sorted[0].FromKM > 0.001 {
		return fmt.Errorf("the first zone must start at 0 km")
	}
	for i := 1; i < len(sorted); i++ {
		if sorted[i].FromKM < sorted[i-1].ToKM-0.0001 {
			return fmt.Errorf("zones %q and %q overlap", label(sorted[i-1]), label(sorted[i]))
		}
		if sorted[i].FromKM > sorted[i-1].ToKM+0.001 {
			return fmt.Errorf("zones %q and %q leave a gap", label(sorted[i-1]), label(sorted[i]))
		}
	}
	return nil
}

// ZoneViewsToModels gives every saved band an id and a readable default name.
func ZoneViewsToModels(zones []ZoneView) []Zone {
	sorted := append([]ZoneView(nil), zones...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].FromKM < sorted[j].FromKM })
	out := make([]Zone, 0, len(sorted))
	for _, view := range sorted {
		priority := view.Priority
		if priority <= 0 {
			priority = 100
		}
		kind := strings.TrimSpace(view.Kind)
		if kind == "" {
			kind = "band"
		}
		name := strings.TrimSpace(view.Name)
		if name == "" {
			if kind == "band" {
				name = fmt.Sprintf("%s – %s", formatKMPlain(view.FromKM), formatKMPlain(view.ToKM))
			} else {
				name = "Delivery area"
			}
		}
		zone := Zone{
			ID:       uuid.New(),
			Name:     name,
			Kind:     kind,
			FeeMinor: view.FeeMinor,
			Priority: priority,
		}
		if len(view.Geometry) > 0 {
			zone.Geometry = models.JSONB(view.Geometry)
		}
		if kind == "band" {
			from := view.FromKM
			to := view.ToKM
			zone.FromKM = &from
			zone.ToKM = &to
		}
		out = append(out, zone)
	}
	return out
}

func zoneViews(zones []Zone) []ZoneView {
	out := make([]ZoneView, 0, len(zones))
	for _, zone := range zones {
		view := ZoneView{Name: zone.Name, FeeMinor: zone.FeeMinor, Kind: zone.Kind, Priority: zone.Priority, Geometry: json.RawMessage(zone.Geometry)}
		if zone.FromKM != nil {
			view.FromKM = *zone.FromKM
		}
		if zone.ToKM != nil {
			view.ToKM = *zone.ToKM
		}
		out = append(out, view)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].FromKM < out[j].FromKM })
	return out
}

func formatKMPlain(km float64) string {
	if math.Abs(km-math.Round(km)) < 0.001 {
		return fmt.Sprintf("%.0f km", km)
	}
	return fmt.Sprintf("%.1f km", km)
}

// zoneModelsForQuote keeps zone ids stable between preview and quote calls.
func zoneModelsForQuote(zones []ZoneView) []Zone {
	out := make([]Zone, 0, len(zones))
	for _, view := range zones {
		from := view.FromKM
		to := view.ToKM
		name := view.Name
		if name == "" {
			name = fmt.Sprintf("%s – %s", formatKMPlain(from), formatKMPlain(to))
		}
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("%s|%.4f|%.4f", name, from, to)))
		out = append(out, Zone{
			ID:       id,
			Name:     name,
			Kind:     "band",
			FromKM:   &from,
			ToKM:     &to,
			FeeMinor: view.FeeMinor,
		})
	}
	return out
}
