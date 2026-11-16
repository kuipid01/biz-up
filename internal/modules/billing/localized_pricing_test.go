package billing

import "testing"

func TestGDPMultiplierBPS(t *testing.T) {
	cases := []struct {
		name string
		gdp  float64
		want int64
	}{
		{"nigeria baseline", 1620, 10_000},
		{"below baseline", 1000, 9_690},
		{"south africa", 6000, 12_190},
		{"mauritius", 11000, 14_690},
		{"very low gdp", 100, 9_240},
		{"ceiling", 20000, 16_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gdpMultiplierBPS(tc.gdp); got != tc.want {
				t.Fatalf("gdpMultiplierBPS(%v) = %d, want %d", tc.gdp, got, tc.want)
			}
		})
	}
}

func TestConvertMinorToLocalCurrency(t *testing.T) {
	cases := []struct {
		name      string
		amount    int64
		to        string
		rateNanos int64
		want      int64
	}{
		{"ghana cedi", 350_000, "GHS", 110_000_000_000, 3_182},
		{"kenyan shilling", 350_000, "KES", 11_500_000_000, 30_435},
		{"west african cfa", 350_000, "XOF", 2_500_000_000, 1_400},
		{"same currency", 350_000, "NGN", 1_000_000_000, 350_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := convertMinor(tc.amount, "NGN", tc.to, tc.rateNanos)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("convertMinor() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRoundPriceMinor(t *testing.T) {
	if got := roundPriceMinor(3_182); got != 3_200 {
		t.Fatalf("roundPriceMinor(3182) = %d, want 3200", got)
	}
	if got := roundPriceMinor(3_149); got != 3_100 {
		t.Fatalf("roundPriceMinor(3149) = %d, want 3100", got)
	}
	if got := roundPriceMinor(0); got != 0 {
		t.Fatalf("roundPriceMinor(0) = %d, want 0", got)
	}
}
