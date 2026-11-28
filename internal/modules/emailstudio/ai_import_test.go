package emailstudio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

type fakeProvider struct {
	responses []string
	requests  []ai.Request
	err       error
}

func (f *fakeProvider) GenerateStructured(_ context.Context, req ai.Request) (ai.Response, error) {
	f.requests = append(f.requests, req)
	if f.err != nil {
		return ai.Response{}, f.err
	}
	if len(f.responses) == 0 {
		return ai.Response{}, fmt.Errorf("no queued response")
	}
	next := f.responses[0]
	f.responses = f.responses[1:]
	return ai.Response{JSON: json.RawMessage(next), Model: "fake", Provider: "fake", RequestID: "req-1"}, nil
}

func TestImportPromptIsScopedToEmailType(t *testing.T) {
	campaign := ImportPrompt("campaign", StoreFacts{Name: "Atelier", PrimaryColor: "#111111"}, "")
	if !strings.Contains(campaign, "{{store.name}}") {
		t.Fatalf("campaign prompt is missing store variables:\n%s", campaign)
	}
	if strings.Contains(campaign, "{{order.number}}") {
		t.Fatalf("campaign prompt must not offer order variables:\n%s", campaign)
	}
	if !strings.Contains(campaign, "MY REQUEST") || !strings.Contains(campaign, "Return the complete HTML document only") {
		t.Fatalf("prompt is not a copy-paste brief:\n%s", campaign)
	}

	order := ImportPrompt("order_confirmation", StoreFacts{}, "")
	if !strings.Contains(order, "{{order.number}}") {
		t.Fatalf("order prompt is missing order variables:\n%s", order)
	}
	if !strings.Contains(order, "{{store.logo_url}}") {
		t.Fatalf("prompt must teach the logo variable:\n%s", order)
	}
}

func TestImportPromptTeachesSupportedSyntaxOnly(t *testing.T) {
	prompt := ImportPrompt("order_confirmation", StoreFacts{}, "")
	for _, expected := range []string{"{{#if", "{{else}}", "{{/if}}", "Not supported: {{#each}}", "{{links.order_url}}"} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("prompt does not mention %q", expected)
		}
	}
}

func TestImportDrafterStripsCodeFence(t *testing.T) {
	payload, err := json.Marshal(ImportDraft{
		Name: "  Warm confirmation  ",
		HTML: "```html\n<!doctype html><html><body>hi</body></html>\n```",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	provider := &fakeProvider{responses: []string{string(payload)}}
	drafter := NewImportDrafter(provider)

	draft, err := drafter.Draft(context.Background(), ImportDraftRequest{
		EmailType: "order_confirmation",
		Prompt:    "A warm confirmation",
		Facts:     StoreFacts{Name: "Atelier"},
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if draft.Name != "Warm confirmation" {
		t.Fatalf("name = %q, want trimmed name", draft.Name)
	}
	if !strings.HasPrefix(draft.HTML, "<!doctype html>") {
		t.Fatalf("code fence was not stripped: %q", draft.HTML)
	}
	if len(provider.requests) != 1 || len(provider.requests[0].Schema) == 0 {
		t.Fatalf("expected one schema-bound request, got %d", len(provider.requests))
	}
	if !strings.Contains(provider.requests[0].Prompt, "Atelier") {
		t.Fatalf("store facts were not sent to the model")
	}
}

func TestImportDrafterRepairExplainsFailures(t *testing.T) {
	provider := &fakeProvider{responses: []string{`{"name":"Fixed","html":"<!doctype html><html><body>fixed</body></html>"}`}}
	drafter := NewImportDrafter(provider)

	if _, err := drafter.Repair(context.Background(), ImportDraftRequest{EmailType: "welcome", Prompt: "hello"},
		"<!doctype html><html><body>{{order.date}}</body></html>",
		[]string{`"order.date" is not a known variable.`},
	); err != nil {
		t.Fatalf("repair: %v", err)
	}
	sent := provider.requests[0].Prompt
	for _, expected := range []string{"failed these import checks", `"order.date" is not a known variable.`, "PREVIOUS HTML"} {
		if !strings.Contains(sent, expected) {
			t.Fatalf("repair prompt is missing %q", expected)
		}
	}
}

func TestImportDrafterMarksUnavailableProvider(t *testing.T) {
	drafter := NewImportDrafter(ai.Unavailable{})
	if drafter.Available() {
		t.Fatal("an unavailable provider must not report AI as available")
	}
	if _, err := drafter.Draft(context.Background(), ImportDraftRequest{Prompt: "x"}); err == nil {
		t.Fatal("expected an error when the provider is not configured")
	}
}

func TestImportImagesValidatesReferenceImage(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("fake png bytes"))
	images, err := importImages(&GenerateImageInput{MIME: "image/png", Data: png})
	if err != nil {
		t.Fatalf("png rejected: %v", err)
	}
	if len(images) != 1 || images[0].MIME != "image/png" {
		t.Fatalf("unexpected images: %+v", images)
	}

	fromDataURL, err := importImages(&GenerateImageInput{Data: "data:image/jpeg;base64," + png})
	if err != nil {
		t.Fatalf("data URL rejected: %v", err)
	}
	if fromDataURL[0].MIME != "image/jpeg" {
		t.Fatalf("mime was not read from the data URL: %+v", fromDataURL)
	}

	if _, err := importImages(&GenerateImageInput{MIME: "image/svg+xml", Data: png}); err == nil {
		t.Fatal("svg must be rejected")
	}
	if _, err := importImages(&GenerateImageInput{MIME: "image/png", Data: "not base64!"}); err == nil {
		t.Fatal("invalid base64 must be rejected")
	}
	oversized := base64.StdEncoding.EncodeToString(make([]byte, maxImportImageBytes+1))
	if _, err := importImages(&GenerateImageInput{MIME: "image/png", Data: oversized}); err == nil {
		t.Fatal("oversized image must be rejected")
	}
}
