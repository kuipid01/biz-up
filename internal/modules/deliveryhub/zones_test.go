package deliveryhub

import "testing"

func TestValidateZoneViews(t *testing.T) {
	cases := []struct {
		name    string
		zones   []ZoneView
		wantErr bool
	}{
		{
			name: "valid bands",
			zones: []ZoneView{
				{FromKM: 0, ToKM: 3, FeeMinor: 100000},
				{FromKM: 3, ToKM: 6, FeeMinor: 170000},
			},
		},
		{
			name: "gap is rejected",
			zones: []ZoneView{
				{FromKM: 0, ToKM: 3, FeeMinor: 100000},
				{FromKM: 5, ToKM: 8, FeeMinor: 200000},
			},
			wantErr: true,
		},
		{
			name:    "must start at zero",
			zones:   []ZoneView{{FromKM: 1, ToKM: 4, FeeMinor: 100000}},
			wantErr: true,
		},
		{
			name:    "empty",
			zones:   nil,
			wantErr: true,
		},
		{
			name:    "ends before it starts",
			zones:   []ZoneView{{FromKM: 4, ToKM: 4, FeeMinor: 100000}},
			wantErr: true,
		},
		{
			name:    "negative fee",
			zones:   []ZoneView{{FromKM: 0, ToKM: 4, FeeMinor: -1}},
			wantErr: true,
		},
		{
			name: "overlap",
			zones: []ZoneView{
				{FromKM: 0, ToKM: 5, FeeMinor: 100000},
				{FromKM: 3, ToKM: 8, FeeMinor: 200000},
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateZoneViews(tc.zones)
			if tc.wantErr && err == nil {
				t.Fatal("expected an error, got none")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestZoneViewsNameAndOrder(t *testing.T) {
	zones := ZoneViewsToModels([]ZoneView{
		{FromKM: 3, ToKM: 6, FeeMinor: 170000},
		{FromKM: 0, ToKM: 3, FeeMinor: 100000},
	})
	if len(zones) != 2 {
		t.Fatalf("zones = %d, want 2", len(zones))
	}
	if zones[0].Name != "0 km – 3 km" {
		t.Fatalf("first name = %q", zones[0].Name)
	}
	if zones[1].Name != "3 km – 6 km" {
		t.Fatalf("second name = %q", zones[1].Name)
	}
	for _, zone := range zones {
		if zone.ID.String() == "" || zone.Kind != "band" {
			t.Fatalf("zone not ready to save: %#v", zone)
		}
	}
}

func TestZoneQuoteUsesSavedBands(t *testing.T) {
	store := liveStore()
	store.ActiveMethod = MethodZones
	store.Zones = zoneModelsForQuote([]ZoneView{
		{FromKM: 0, ToKM: 3, FeeMinor: 100000},
		{FromKM: 3, ToKM: 6, FeeMinor: 170000},
	})

	near := quoteFee(t, store, pointAt(2), 2000000)
	if near.FeeMinor != 100000 {
		t.Fatalf("near fee = %d, want 100000", near.FeeMinor)
	}
	if near.Zone == nil || near.Zone.Name == "" {
		t.Fatalf("near zone = %#v", near.Zone)
	}

	mid := quoteFee(t, store, pointAt(4), 2000000)
	if mid.FeeMinor != 170000 {
		t.Fatalf("mid fee = %d, want 170000", mid.FeeMinor)
	}
	if mid.Zone == nil || mid.Zone.Name != "3 km – 6 km" {
		t.Fatalf("mid zone = %#v", mid.Zone)
	}

	_, failure := GetDeliveryQuote(store, pointAt(10), Cart{SubtotalMinor: 2000000, Currency: "NGN"}, fixedNow())
	wantCode(t, failure, CodeOutOfRange)
}
