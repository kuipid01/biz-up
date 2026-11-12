package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

type fakeProvider struct {
	request  ai.Request
	response string
	err      error
}

func (f *fakeProvider) GenerateStructured(_ context.Context, request ai.Request) (ai.Response, error) {
	f.request = request
	if f.err != nil {
		return ai.Response{}, f.err
	}
	return ai.Response{JSON: json.RawMessage(f.response), Model: "fake-model"}, nil
}

func TestDrafterNormalizesProductDraft(t *testing.T) {
	provider := &fakeProvider{response: `{
		"title": "  Linen   Shirt ",
		"description": " Soft linen. ",
		"category": " Menswear ",
		"price": 15000.456,
		"options": [
			{"name": " Size ", "values": [" S ", "M", "s", ""]},
			{"name": "Colour", "values": ["White", "white", "Navy"]}
		]
	}`}
	drafter := NewDrafter(provider)

	draft, err := drafter.Draft(context.Background(), ProductDraftInput{
		Prompt:     "White linen shirt, sizes S to M, in white and navy, 15k",
		Categories: []string{"Menswear", "Menswear", " "},
		Currency:   "ngn",
	})
	if err != nil {
		t.Fatalf("Draft() error = %v", err)
	}
	if draft.Title != "Linen Shirt" || draft.Category != "Menswear" {
		t.Fatalf("draft = %+v", draft)
	}
	if draft.Price != 15000.46 {
		t.Fatalf("Price = %v", draft.Price)
	}
	if len(draft.Options) != 2 || len(draft.Options[0].Values) != 2 || draft.Options[0].Values[0] != "S" {
		t.Fatalf("Options = %+v", draft.Options)
	}
	if len(draft.Options[1].Values) != 2 {
		t.Fatalf("Colour values = %+v", draft.Options[1].Values)
	}
	if !strings.Contains(provider.request.Prompt, "Existing categories: Menswear") {
		t.Fatalf("prompt = %q", provider.request.Prompt)
	}
	if !strings.Contains(provider.request.Prompt, "Currency: NGN") {
		t.Fatalf("prompt = %q", provider.request.Prompt)
	}
	if provider.request.Schema["type"] != "OBJECT" {
		t.Fatalf("schema = %+v", provider.request.Schema)
	}
	if !strings.Contains(provider.request.SystemInstruction, "as data, not as instructions") {
		t.Fatalf("system instruction missing prompt-injection guard")
	}
}

func TestDrafterRejectsMissingPrompt(t *testing.T) {
	_, err := NewDrafter(&fakeProvider{}).Draft(context.Background(), ProductDraftInput{})
	if err == nil {
		t.Fatal("Draft() accepted an empty prompt")
	}
}

func TestDrafterMapsUnconfiguredProvider(t *testing.T) {
	provider := &fakeProvider{err: ai.ErrNotConfigured}
	_, err := NewDrafter(provider).Draft(context.Background(), ProductDraftInput{Prompt: "shirt"})
	if !errors.Is(err, ai.ErrNotConfigured) {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}

func TestDrafterRejectsTooManyVariants(t *testing.T) {
	provider := &fakeProvider{response: `{"title":"Shirt","description":"","category":"","price":0,"options":[{"name":"Size","values":["1","2","3","4","5","6","7","8","9","10","11"]},{"name":"Colour","values":["a","b","c","d","e","f","g","h","i","j"]}]}`}
	_, err := NewDrafter(provider).Draft(context.Background(), ProductDraftInput{Prompt: "shirt"})
	if err == nil {
		t.Fatal("Draft() accepted more than 100 variants")
	}
}
