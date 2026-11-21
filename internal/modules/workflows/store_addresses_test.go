package workflows

import "testing"

func TestNormalizePhone(t *testing.T) {
	cases := []struct {
		name    string
		country string
		phone   string
		want    string
	}{
		{name: "nigerian local number gains +234", country: "NG", phone: "09157016669", want: "+2349157016669"},
		{name: "spaces and dashes are dropped", country: "NG", phone: "0915 701-6669", want: "+2349157016669"},
		{name: "international form is kept", country: "NG", phone: "+234 915 701 6669", want: "+2349157016669"},
		{name: "country code typed without plus", country: "NG", phone: "2349157016669", want: "+2349157016669"},
		{name: "international 00 prefix", country: "NG", phone: "002349157016669", want: "+2349157016669"},
		{name: "ghana local number", country: "GH", phone: "0241234567", want: "+233241234567"},
		{name: "unknown country is left alone", country: "", phone: "09157016669", want: "09157016669"},
		{name: "empty stays empty", country: "NG", phone: "  ", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizePhone(tc.country, tc.phone); got != tc.want {
				t.Fatalf("normalizePhone(%q, %q) = %q, want %q", tc.country, tc.phone, got, tc.want)
			}
		})
	}
}

// The saved address that made Terminal Africa reject the setup stored a local
// number; the carrier copy must carry the international form.
func TestStoreAddressInputSendsInternationalPhone(t *testing.T) {
	input := StoreAddress{Name: "stephen adegoke", Country: "NG", Phone: "09157016669"}.addressInput()
	if input.Phone != "+2349157016669" {
		t.Fatalf("carrier address phone = %q", input.Phone)
	}
}
