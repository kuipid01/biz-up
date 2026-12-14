package emailstudio

import (
	"strings"
	"testing"

	platformmail "github.com/kuipid01/bizup/internal/platform/email"
)

// TestUnifiedRenderChecks runs the full template checks for the shared look:
// no unresolved placeholders, a primary button, the Biztika footer credit,
// the store-led header, the ink scale, and a plain-text version with full
// links. It also pins the campaign unsubscribe rules.
func TestUnifiedRenderChecks(t *testing.T) {
	platformmail.ConfigureBrand(platformmail.Brand{
		SiteURL:     "https://app.biztika.app",
		LogoURL:     "https://res.cloudinary.com/demo/image/upload/v1/bizup/email/biztika-logo.png",
		LogoDarkURL: "https://res.cloudinary.com/demo/image/upload/v1/bizup/email/biztika-logo-dark.png",
	})
	defer platformmail.ConfigureBrand(platformmail.Brand{})

	order := DefaultBlocks("order_confirmation")
	result, err := RenderEmail("order_confirmation", order, SampleData("order_confirmation"), Settings{})
	if err != nil {
		t.Fatalf("render order: %v", err)
	}
	for _, want := range []string{
		"Atelier", "BU-1042", "em-btn", "em-surface", "Sent with",
		"Silk Aso-Oke Set", "#f6f1e8", "border-radius:16px",
	} {
		if !strings.Contains(result.HTML, want) {
			t.Errorf("order HTML missing %q", want)
		}
	}
	if strings.Contains(result.HTML, "{{") {
		t.Errorf("order HTML has unresolved placeholders: %s", firstToken(result.HTML))
	}
	if strings.Contains(result.HTML, ">Unsubscribe</a>") {
		t.Error("transactional order mail must not show unsubscribe")
	}
	if !strings.Contains(result.Text, "https://aishasatelier.com/orders/BU-1042") {
		t.Errorf("order text version lost the full order link:\n%s", result.Text)
	}
	if len(result.HTML) > 100*1024 {
		t.Errorf("order HTML is %d bytes, over the 100KB limit", len(result.HTML))
	}

	// Campaign mail: product grid, discount, store details, unsubscribe.
	campaignBlocks := []Block{
		{ID: "h", Type: "heading", Props: map[string]any{"text": "New in from {{store.name}}", "size": 24}},
		{ID: "g", Type: "productGrid", Props: map[string]any{}},
		{ID: "p", Type: "product", Props: map[string]any{"name": "Silk Aso-Oke Set", "note": "Indigo", "price": "NGN 38,500"}},
		{ID: "d", Type: "discount", Props: map[string]any{"code": "WELCOME10", "note": "10% off"}},
		{ID: "s", Type: "storeDetails", Props: map[string]any{}},
		{ID: "b", Type: "button", Props: map[string]any{"label": "Shop now", "href": "{{links.store_url}}"}},
	}
	campaign, err := RenderEmail("campaign", campaignBlocks, SampleData("campaign"), Settings{})
	if err != nil {
		t.Fatalf("render campaign: %v", err)
	}
	for _, want := range []string{"WELCOME10", ">Unsubscribe</a>", "Silk Aso-Oke Set", "em-btn"} {
		if !strings.Contains(campaign.HTML, want) {
			t.Errorf("campaign HTML missing %q", want)
		}
	}
	if !strings.Contains(campaign.Text, "Unsubscribe: https://") {
		t.Errorf("campaign text version has no unsubscribe line:\n%s", campaign.Text)
	}
	if !strings.Contains(campaign.Text, "Code: WELCOME10") {
		t.Errorf("campaign text version lost the discount code:\n%s", campaign.Text)
	}

	// Unknown block types still fail, and validation now accepts the four
	// new types.
	if _, err := RenderEmail("campaign", []Block{{ID: "x", Type: "nope", Props: map[string]any{}}}, SampleData("campaign"), Settings{}); err == nil {
		t.Error("unknown block type must fail")
	}
	for _, blockType := range []string{"product", "productGrid", "discount", "storeDetails"} {
		found := false
		for _, registered := range BlockTypes() {
			if registered == blockType {
				found = true
			}
		}
		if !found {
			t.Errorf("block type %q is not registered", blockType)
		}
	}
}

// TestUnifiedRenderEscapesHostileContent checks campaign safety: script
// text, javascript links and raw HTML content never reach the document as
// markup.
func TestUnifiedRenderEscapesHostileContent(t *testing.T) {
	blocks := []Block{
		{ID: "t", Type: "text", Props: map[string]any{"text": `<script>alert(1)</script>`}},
		{ID: "b", Type: "button", Props: map[string]any{"label": "Click", "href": "javascript:alert(1)"}},
		{ID: "i", Type: "image", Props: map[string]any{"src": "data:text/html,<script>x</script>", "alt": "x"}},
		{ID: "h", Type: "html", Props: map[string]any{"html": `<p onclick="x()">Hi</p><script>y</script>`}},
	}
	result, err := RenderEmail("campaign", blocks, SampleData("campaign"), Settings{})
	if err != nil {
		t.Fatalf("render hostile: %v", err)
	}
	for _, bad := range []string{"<script>alert", "javascript:alert", "onclick=", "<script>y"} {
		if strings.Contains(result.HTML, bad) {
			t.Errorf("hostile content reached the document: %q", bad)
		}
	}
	if !strings.Contains(result.HTML, "&lt;script&gt;") {
		t.Error("script text was not escaped")
	}
}
