package service

import "testing"

func TestParsePriceToMinorUnits(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		exponent int
		want     int64
		wantErr  bool
	}{
		{name: "formatted decimal", value: "12,500.00", exponent: 2, want: 1250000},
		{name: "currency symbol", value: "₦12,500", exponent: 2, want: 1250000},
		{name: "currency code", value: "USD 12.50", exponent: 2, want: 1250},
		{name: "existing minor units", value: "100000", exponent: 2, want: 100000},
		{name: "one decimal place", value: "12.5", exponent: 2, want: 1250},
		{name: "small amount", value: "0.01", exponent: 2, want: 1},
		{name: "zero decimal currency", value: "¥1,000", exponent: 0, want: 1000},
		{name: "three decimal currency", value: "1.234", exponent: 3, want: 1234},
		{name: "extra zero decimal", value: "12.500", exponent: 2, want: 1250},
		{name: "too many decimals", value: "12.345", exponent: 2, wantErr: true},
		{name: "negative", value: "-1", exponent: 2, wantErr: true},
		{name: "empty", value: "", exponent: 2, wantErr: true},
		{name: "letters only", value: "USD", exponent: 2, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parsePriceToMinorUnits(test.value, test.exponent)
			if test.wantErr {
				if err == nil {
					t.Fatalf("parsePriceToMinorUnits(%q) = %d, want error", test.value, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("parsePriceToMinorUnits(%q) = %d, want %d", test.value, got, test.want)
			}
		})
	}
}

func TestCurrencyMinorUnitExponent(t *testing.T) {
	for currency, want := range map[string]int{
		"NGN": 2,
		"USD": 2,
		"JPY": 0,
		"KWD": 3,
		"CLF": 4,
	} {
		if got := currencyMinorUnitExponent(currency); got != want {
			t.Fatalf("currencyMinorUnitExponent(%q) = %d, want %d", currency, got, want)
		}
	}
}
