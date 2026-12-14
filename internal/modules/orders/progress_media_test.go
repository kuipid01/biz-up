package orders

import (
	"strings"
	"testing"
)

// TestValidateProgressMedia checks the MVP posting rules: a valid image or
// video post passes cleaned, and a bad kind, a non-http URL or an overlong
// caption is refused.
func TestValidateProgressMedia(t *testing.T) {
	kind, url, caption, err := validateProgressMedia(AddProgressMediaInput{
		Kind: " VIDEO ", URL: " https://cdn.example.com/clip.mp4 ", Caption: " Packing your order ",
	})
	if err != nil {
		t.Fatalf("valid input refused: %v", err)
	}
	if kind != "video" || url != "https://cdn.example.com/clip.mp4" || caption != "Packing your order" {
		t.Fatalf("unexpected cleaned values: %q %q %q", kind, url, caption)
	}

	for name, in := range map[string]AddProgressMediaInput{
		"bad kind":     {Kind: "audio", URL: "https://cdn.example.com/a.mp3"},
		"script url":   {Kind: "image", URL: "javascript:alert(1)"},
		"empty url":    {Kind: "image", URL: " "},
		"long caption": {Kind: "image", URL: "https://cdn.example.com/a.jpg", Caption: strings.Repeat("x", 256)},
	} {
		if _, _, _, err := validateProgressMedia(in); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}
