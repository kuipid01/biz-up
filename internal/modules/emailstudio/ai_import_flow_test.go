package emailstudio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kuipid01/bizup/internal/modules/billing"
	"github.com/kuipid01/bizup/internal/modules/wallets"
	"github.com/kuipid01/bizup/internal/platform/ai"
)

func mustDraftJSON(t *testing.T, name, html string) string {
	t.Helper()
	payload, err := json.Marshal(ImportDraft{Name: name, HTML: html})
	if err != nil {
		t.Fatalf("marshal draft: %v", err)
	}
	return string(payload)
}

func tinyPNG(t *testing.T) GenerateImageInput {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := 0; x < 4; x++ {
		for y := 0; y < 4; y++ {
			img.Set(x, y, color.RGBA{R: 30, G: 30, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return GenerateImageInput{MIME: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes())}
}

// assertUsableEmail checks the generated document survives the import rules and
// can actually be rendered by the sender.
func assertUsableEmail(t *testing.T, result *GenerateHTMLResult, emailType string) {
	t.Helper()
	if len(result.Validation.Errors) > 0 {
		t.Fatalf("generated email still has blocking issues: %v", result.Validation.Errors)
	}
	if strings.TrimSpace(result.Name) == "" {
		t.Fatal("generated email has no template name")
	}
	if !strings.Contains(strings.ToLower(result.HTML), "<!doctype html") {
		t.Fatalf("generated email is not a document: %.120q", result.HTML)
	}
	if _, err := RenderEmail(emailType, []Block{{
		ID: "imported", Type: "html", Props: map[string]any{"html": result.HTML},
	}}, SampleData(emailType), Settings{}); err != nil {
		t.Fatalf("generated email does not render: %v", err)
	}
}

// TestAIImportFlowRepairsInvalidDraft is the end-to-end proof with a stub
// provider: the brief carries store facts, the first draft fails validation,
// and the repair pass produces a document that imports and renders.
func TestAIImportFlowRepairsInvalidDraft(t *testing.T) {
	db := studioDB(t)
	fixture := newStudioFixture(t, db)
	ctx := context.Background()
	service := newStudioService(db, &staticSender{}, false)

	broken := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><p>Order {{order.date}}</p></body></html>`
	fixed := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><p>Order {{order.number}}</p><a href="{{links.order_url}}">Track</a></body></html>`
	provider := &fakeProvider{responses: []string{
		mustDraftJSON(t, "Broken draft", broken),
		mustDraftJSON(t, "Fixed draft", fixed),
	}}
	service.SetImportDrafter(NewImportDrafter(provider))

	brief, err := service.ImportBrief(ctx, fixture.businessID, "order_confirmation")
	if err != nil {
		t.Fatalf("ImportBrief: %v", err)
	}
	if !brief.Available {
		t.Fatal("a wired provider must report AI as available")
	}
	for _, expected := range []string{"Email Studio E2E", "{{order.number}}", "MY REQUEST", "{{links.order_url}}"} {
		if !strings.Contains(brief.Prompt, expected) {
			t.Fatalf("brief is missing %q", expected)
		}
	}

	result, err := service.GenerateHTML(ctx, fixture.businessID, GenerateHTMLInput{
		Prompt:    "A clean order confirmation with the order number and a track link.",
		EmailType: "order_confirmation",
	})
	if err != nil {
		t.Fatalf("GenerateHTML: %v", err)
	}
	if !result.Repaired {
		t.Fatal("expected the invalid draft to trigger a repair pass")
	}
	if len(provider.requests) != 2 {
		t.Fatalf("provider calls = %d, want draft + repair", len(provider.requests))
	}
	if !strings.Contains(provider.requests[1].Prompt, "order.date") {
		t.Fatal("repair request did not explain the failed variable")
	}
	if !strings.Contains(provider.requests[1].Prompt, broken) {
		t.Fatal("repair request did not include the previous document")
	}
	if strings.Contains(result.HTML, "{{order.date}}") || !strings.Contains(result.HTML, "{{order.number}}") {
		t.Fatalf("repaired document is wrong: %s", result.HTML)
	}
	assertUsableEmail(t, result, "order_confirmation")
}

// TestLiveGeminiImportFlow runs the same path against the real provider. It
// needs both LIVE_AI_TESTS=1 and GEMINI_API_KEY, and it uses the production
// billing meter. The opt-in keeps ordinary test runs off the network: the
// provider is slow, costs money, and fails under load.
func TestLiveGeminiImportFlow(t *testing.T) {
	db := studioDB(t)
	key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if strings.TrimSpace(os.Getenv("LIVE_AI_TESTS")) != "1" {
		t.Skip("set LIVE_AI_TESTS=1 to run live AI generation")
	}
	if key == "" {
		t.Skip("GEMINI_API_KEY is not set; skipping live Gemini generation")
	}

	fixture := newStudioFixture(t, db)
	service := newStudioService(db, &staticSender{}, false)
	provider, err := ai.NewGemini(ai.GeminiConfig{
		APIKey:  key,
		Model:   strings.TrimSpace(os.Getenv("GEMINI_MODEL")),
		BaseURL: strings.TrimSpace(os.Getenv("GEMINI_BASE_URL")),
	})
	if err != nil {
		t.Fatalf("NewGemini: %v", err)
	}
	drafter := NewImportDrafter(provider)
	drafter.SetUsageMeter(billing.New(billing.NewRepository(db), wallets.NewRepository(db), billing.Config{Currency: "NGN"}))
	service.SetImportDrafter(drafter)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	brief, err := service.ImportBrief(ctx, fixture.businessID, "order_confirmation")
	if err != nil {
		t.Fatalf("ImportBrief: %v", err)
	}
	if !brief.Available || !strings.Contains(brief.Prompt, "Email Studio E2E") {
		t.Fatalf("brief is wrong: available=%v", brief.Available)
	}

	text, err := service.GenerateHTML(ctx, fixture.businessID, GenerateHTMLInput{
		Prompt:    "A premium order confirmation: store name header, order number, a short thank-you, delivery details and a track-order button. Keep it clean and warm.",
		EmailType: "order_confirmation",
	})
	if err != nil {
		t.Fatalf("text generation: %v", err)
	}
	t.Logf("text generation: %d bytes, repaired=%v, warnings=%d, variables=%d, order_number=%v, logo=%v",
		len(text.HTML), text.Repaired, len(text.Validation.Warnings),
		strings.Count(text.HTML, "{{"), strings.Contains(text.HTML, "{{order.number}}"),
		strings.Contains(text.HTML, "{{store.logo_url}}"))
	assertUsableEmail(t, text, "order_confirmation")

	reference := tinyPNG(t)
	withImage, err := service.GenerateHTML(ctx, fixture.businessID, GenerateHTMLInput{
		Prompt:    "Match the attached reference layout: black header, centred title, order summary table and a minimal footer.",
		EmailType: "order_confirmation",
		Image:     &reference,
	})
	if err != nil {
		t.Fatalf("image generation: %v", err)
	}
	t.Logf("image generation: %d bytes, repaired=%v, warnings=%d, variables=%d, order_number=%v, logo=%v",
		len(withImage.HTML), withImage.Repaired, len(withImage.Validation.Warnings),
		strings.Count(withImage.HTML, "{{"), strings.Contains(withImage.HTML, "{{order.number}}"),
		strings.Contains(withImage.HTML, "{{store.logo_url}}"))
	assertUsableEmail(t, withImage, "order_confirmation")
}
