package customers

import "testing"

// strPtr points at a phone value for the tests.
func strPtr(value string) *string { return &value }

// TestHasRealName proves a phone stored as the first name is a placeholder and
// the buyer still has to give a real name.
func TestHasRealName(t *testing.T) {
	cases := []struct {
		name string
		cust *Customer
		want bool
	}{
		{"nil customer", nil, false},
		{"empty name", &Customer{}, false},
		{"phone as first name", &Customer{FirstName: "+2348012345678", Phone: strPtr("+2348012345678")}, false},
		{"phone-like without phone column", &Customer{FirstName: "08012345678"}, false},
		{"real name", &Customer{FirstName: "Tunde", LastName: "Bakare", Phone: strPtr("+2348012345678")}, true},
		{"first name only", &Customer{FirstName: "Ada"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cust.HasRealName(); got != tc.want {
				t.Fatalf("HasRealName() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIsPlaceholderName proves the collected-name check rejects blanks and
// phone numbers but accepts a person's name.
func TestIsPlaceholderName(t *testing.T) {
	if !IsPlaceholderName("", "+2348012345678") {
		t.Fatal("empty name must be a placeholder")
	}
	if !IsPlaceholderName("+2348012345678", "+2348012345678") {
		t.Fatal("phone number must be a placeholder")
	}
	if IsPlaceholderName("Tunde Bakare", "+2348012345678") {
		t.Fatal("real name must not be a placeholder")
	}
}

// TestSplitName proves collected names split into first and last parts.
func TestSplitName(t *testing.T) {
	first, last := SplitName("Tunde Bakare")
	if first != "Tunde" || last != "Bakare" {
		t.Fatalf("SplitName(Tunde Bakare) = %q, %q", first, last)
	}
	first, last = SplitName("  Ada  ")
	if first != "Ada" || last != "" {
		t.Fatalf("SplitName(Ada) = %q, %q", first, last)
	}
	if first, last = SplitName(""); first != "" || last != "" {
		t.Fatalf("SplitName(empty) = %q, %q", first, last)
	}
}
