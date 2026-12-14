package deliveries

import "testing"

func TestNormalizePayoutRule(t *testing.T) {
	cases := []struct {
		name       string
		rule       string
		flat       int64
		perKM      int64
		wantRule   string
		wantFlat   int64
		wantPerKM  int64
		wantFailed bool
	}{
		{name: "empty means flat", rule: "", flat: 0, wantRule: PayoutFlat},
		{name: "flat keeps the flat amount", rule: "flat", flat: 50000, perKM: 900, wantRule: PayoutFlat, wantFlat: 50000},
		{name: "per km clears the flat amount", rule: "PER_KM", flat: 50000, perKM: 900, wantRule: PayoutPerKM, wantPerKM: 900},
		{name: "ask keeps both at zero", rule: "ask", flat: 50000, perKM: 900, wantRule: PayoutAsk},
		{name: "unknown rule fails", rule: "hourly", wantFailed: true},
		{name: "negative amount fails", rule: "flat", flat: -1, wantFailed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule, flat, perKM, err := NormalizePayoutRule(tc.rule, tc.flat, tc.perKM)
			if tc.wantFailed {
				if err == nil {
					t.Fatalf("expected an error, got rule %q", rule)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if rule != tc.wantRule || flat != tc.wantFlat || perKM != tc.wantPerKM {
				t.Fatalf("got (%s, %d, %d), want (%s, %d, %d)", rule, flat, perKM, tc.wantRule, tc.wantFlat, tc.wantPerKM)
			}
		})
	}
}

func TestRiderPayout(t *testing.T) {
	if got := RiderPayout(PayoutFlat, 50000, 0, 9.4); got != 50000 {
		t.Fatalf("flat payout = %d, want 50000", got)
	}
	if got := RiderPayout(PayoutPerKM, 0, 900, 4.95); got != 4455 {
		t.Fatalf("per km payout = %d, want 4455", got)
	}
	if got := RiderPayout(PayoutPerKM, 0, 900, 0); got != 0 {
		t.Fatalf("per km payout without a distance = %d, want 0", got)
	}
	if got := RiderPayout(PayoutAsk, 0, 0, 4); got != 0 {
		t.Fatalf("ask payout = %d, want 0", got)
	}
}

func TestParseRiderCommand(t *testing.T) {
	cases := map[string]RiderCommand{
		"Yes, I am Ada":         RiderCommandVerify,
		"yes":                   RiderCommandVerify,
		"rider:verify:abc":      RiderCommandVerify,
		"Available":             RiderCommandAvailable,
		"i am available":        RiderCommandAvailable,
		"rider:available":       RiderCommandAvailable,
		"OFFLINE":               RiderCommandOffline,
		"not available":         RiderCommandOffline,
		"help":                  RiderCommandHelp,
		"where is the address?": RiderCommandUnknown,
		"":                      RiderCommandUnknown,
	}
	for text, want := range cases {
		if got := ParseRiderCommand(text); got != want {
			t.Errorf("ParseRiderCommand(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestFirstNameKeepsButtonTitleShort(t *testing.T) {
	if got := firstName("Chinedu Okonkwo"); got != "Chinedu" {
		t.Fatalf("firstName = %q, want Chinedu", got)
	}
	if got := firstName("Bartholomew"); len(got) > 12 {
		t.Fatalf("firstName = %q, want 12 characters or fewer", got)
	}
	if got := firstName("   "); got != "me" {
		t.Fatalf("firstName of blank = %q, want me", got)
	}
}
