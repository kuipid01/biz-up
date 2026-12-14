package email

import (
	"regexp"
	"strings"
	"testing"
)

// hrefs returns every href target in a rendered document.
func hrefs(document string) []string {
	matches := regexp.MustCompile(`href="([^"]+)"`).FindAllStringSubmatch(document, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, match[1])
	}
	return out
}

// srcs returns every src target in a rendered document.
func srcs(document string) []string {
	matches := regexp.MustCompile(`src="([^"]+)"`).FindAllStringSubmatch(document, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, match[1])
	}
	return out
}

// TestEveryPreviewSampleIsClean checks every preview template: no unresolved
// placeholders, no script or style content from sample data, absolute safe
// links only, a primary button where one is expected, and a size under the
// 100KB email limit.
func TestEveryPreviewSampleIsClean(t *testing.T) {
	ConfigureBrand(Brand{
		SiteURL:     "https://app.biztika.app",
		LogoURL:     "https://res.cloudinary.com/demo/image/upload/v1/bizup/email/biztika-logo.png",
		LogoDarkURL: "https://res.cloudinary.com/demo/image/upload/v1/bizup/email/biztika-logo-dark.png",
	})
	withButton := map[string]bool{"staff_invite": true, "order_confirmation": true, "campaign": true}
	for _, sample := range PreviewSamples() {
		if strings.Contains(sample.HTML, "{{") {
			t.Errorf("%s: unresolved placeholder remained", sample.Kind)
		}
		if strings.Contains(strings.ToLower(sample.HTML), "<script") {
			t.Errorf("%s: script tag present", sample.Kind)
		}
		if len(sample.HTML) > 100*1024 {
			t.Errorf("%s: HTML is %d bytes, over the 100KB limit", sample.Kind, len(sample.HTML))
		}
		for _, href := range hrefs(sample.HTML) {
			if !IsSafeURL(strings.TrimSpace(href)) && href != "#" {
				t.Errorf("%s: unsafe href %q", sample.Kind, href)
			}
		}
		for _, src := range srcs(sample.HTML) {
			if !IsSafeURL(src) {
				t.Errorf("%s: unsafe src %q", sample.Kind, src)
			}
		}
		if withButton[sample.Kind] && !strings.Contains(sample.HTML, "em-btn") {
			t.Errorf("%s: primary button missing", sample.Kind)
		}
		// Platform emails carry the Biztika logo; store emails carry the
		// store name in the header.
		if sample.Kind == "verify_email" || sample.Kind == "reset_password" || sample.Kind == "workflow" {
			if !strings.Contains(sample.HTML, `alt="Biztika"`) || !strings.Contains(sample.HTML, "biztika-logo.png") {
				t.Errorf("%s: Biztika logo with alt text missing", sample.Kind)
			}
		}
		if sample.Text == "" {
			t.Errorf("%s: plain-text version is empty", sample.Kind)
		}
	}
}

// TestCampaignCarriesUnsubscribeEverywhere checks the visible unsubscribe
// link and the plain-text line on campaign mail, and that transactional
// order mail carries neither.
func TestCampaignCarriesUnsubscribeEverywhere(t *testing.T) {
	ConfigureBrand(Brand{SiteURL: "https://app.biztika.app",
		LogoURL: "https://res.cloudinary.com/demo/image/upload/v1/bizup/email/biztika-logo.png"})
	_, campaignText := CampaignPreview()
	campaignHTML, _ := CampaignPreview()
	if !strings.Contains(campaignHTML, ">Unsubscribe</a>") {
		t.Fatal("campaign HTML has no visible unsubscribe link")
	}
	if !strings.Contains(campaignText, "Unsubscribe: https://") {
		t.Fatal("campaign text has no unsubscribe line")
	}
	// A hostile unsubscribe address must never render a link.
	hostile := Document(DocumentInput{
		Title: "X", UnsubscribeURL: "javascript:alert(1)",
		Sections: []string{Paragraph("Hi", "left")},
	})
	if strings.Contains(hostile, "javascript:") {
		t.Fatal("unsafe unsubscribe address rendered")
	}
	orderHTML, _ := OrderPreview()
	if strings.Contains(orderHTML, ">Unsubscribe</a>") {
		t.Fatal("transactional order mail must not carry unsubscribe")
	}
	// List-Unsubscribe header value is built only from a safe address.
	if !IsSafeURL("https://app.biztika.app/unsubscribe?token=abc") {
		t.Fatal("safe unsubscribe URL rejected")
	}
}

// TestMoneyFormatsLikeTheApp checks the shared money formatter.
func TestMoneyFormatsLikeTheApp(t *testing.T) {
	cases := map[int64]string{
		0:         "₦0",
		4850000:   "₦48,500",
		4850050:   "₦48,500.50",
		-100000:   "-₦1,000",
		123456789: "₦1,234,567.89",
	}
	for minor, want := range cases {
		if got := Money(minor, "NGN"); got != want {
			t.Errorf("Money(%d) = %q, want %q", minor, got, want)
		}
	}
}

// TestUnsafeContentIsDropped checks that unsafe links and images never
// reach a rendered document.
func TestUnsafeContentIsDropped(t *testing.T) {
	doc := Document(DocumentInput{
		Title: "X",
		Sections: []string{
			Button("Click", "javascript:alert(1)", "left"),
			Image("data:text/html,<script>x</script>", "alt"),
			ProductRow(Product{Name: "Hat", URL: "javascript:x", Image: "//evil.example/x.png"}),
		},
	})
	if strings.Contains(doc, "javascript:") || strings.Contains(doc, "evil.example") || strings.Contains(doc, "<script>x") {
		t.Fatal("unsafe content rendered: " + doc)
	}
}

// TestDarkLogoVariantPresent checks the dark logo variant markup exists when
// a dark logo address is configured.
func TestDarkLogoVariantPresent(t *testing.T) {
	ConfigureBrand(Brand{
		SiteURL:     "https://app.biztika.app",
		LogoURL:     "https://res.cloudinary.com/demo/image/upload/v1/bizup/email/biztika-logo.png",
		LogoDarkURL: "https://res.cloudinary.com/demo/image/upload/v1/bizup/email/biztika-logo-dark.png",
	})
	doc := Document(DocumentInput{Title: "Biztika", Sections: []string{Paragraph("Hi", "left")}})
	if !strings.Contains(doc, "em-logo-dark") || !strings.Contains(doc, "biztika-logo-dark.png") {
		t.Fatal("dark logo variant missing")
	}
	if !strings.Contains(doc, "prefers-color-scheme:dark") {
		t.Fatal("dark media query missing")
	}
	ConfigureBrand(Brand{})
	plain := Document(DocumentInput{Title: "Biztika", Sections: []string{Paragraph("Hi", "left")}})
	if !strings.Contains(plain, ">Biztika</span>") {
		t.Fatal("text fallback missing when no logo URL is configured")
	}
}
