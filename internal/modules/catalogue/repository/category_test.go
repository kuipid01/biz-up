package repository

import "testing"

func TestCategoryKeyFromName(t *testing.T) {
	cases := map[string]string{
		"Footwear":          "footwear",
		"Home & Kitchen":    "home-kitchen",
		"  Men's / Shoes  ": "men-s-shoes",
		"3D Printing":       "cat-3d-printing",
		"":                  "imported-category",
		"Café Supplies":     "caf-supplies",
	}
	for name, want := range cases {
		if got := categoryKeyFromName(name); got != want {
			t.Errorf("categoryKeyFromName(%q) = %q, want %q", name, got, want)
		}
	}
}
