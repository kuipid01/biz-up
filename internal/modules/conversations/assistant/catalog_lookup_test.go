package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

func TestCatalogQueryTermsAreCleanAndCapped(t *testing.T) {
	query := &catalogQuery{
		Queries: []string{"  Tilapia ", "tilapia", "", "fish fillet"},
		SKUs:    []string{"MFB-TILA-1KG", "Fish Fillet"},
	}
	terms := query.terms()
	want := []string{"Tilapia", "fish fillet", "MFB-TILA-1KG"}
	if len(terms) != len(want) {
		t.Fatalf("terms = %v, want %v", terms, want)
	}
	for i := range want {
		if terms[i] != want[i] {
			t.Fatalf("terms = %v, want %v", terms, want)
		}
	}
}

func TestCatalogQueryEmpty(t *testing.T) {
	if !(&catalogQuery{}).empty() {
		t.Fatal("an empty query must report empty")
	}
	if !((*catalogQuery)(nil)).empty() {
		t.Fatal("a missing query must report empty")
	}
	if (&catalogQuery{Queries: []string{"shirt"}}).empty() {
		t.Fatal("a query with a term must not report empty")
	}
}

func TestMergeStoreProductsKeepsFirstCopy(t *testing.T) {
	first, second := uuid.New(), uuid.New()
	merged := mergeStoreProducts(
		[]StoreProduct{{ID: first, Title: "Tilapia"}},
		[]StoreProduct{{ID: first, Title: "Tilapia"}, {ID: second, Title: "Catfish"}},
	)
	if len(merged) != 2 {
		t.Fatalf("merged length = %d, want 2", len(merged))
	}
	if merged[0].ID != first || merged[1].ID != second {
		t.Fatalf("merged order = %v, want first then second", merged)
	}
}

func TestCatalogueLookupNoteReportsAMiss(t *testing.T) {
	note := catalogueLookupNote([]string{"mackerel"}, nil)
	if !strings.Contains(note, "No active product matched") {
		t.Fatalf("miss note = %q, want an honest miss", note)
	}
	found := []StoreProduct{{ID: uuid.New(), Title: "Whole Tilapia"}}
	hit := catalogueLookupNote([]string{"tilapia"}, found)
	if !strings.Contains(hit, "Whole Tilapia") || !strings.Contains(hit, "Found 1") {
		t.Fatalf("hit note = %q, want the product title and count", hit)
	}
}

func TestNormalizeCatalogSearchAction(t *testing.T) {
	for _, raw := range []string{"catalog_search", "search_products", "get_product", "Lookup_Products"} {
		if got := normalizeAction(raw); got != catalogSearchAction {
			t.Fatalf("normalizeAction(%q) = %q, want %q", raw, got, catalogSearchAction)
		}
	}
}

func TestAssistantSearchesLiveShopBeforeAnswering(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	tilapiaID := uuid.New()

	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "do you have tilapia", ProviderMessageID: "wamid.lookup.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "Fish Shop", Currency: "NGN"},
		activeCount:  5,
		// The first catalogue pass is a miss; only the model's own look-up finds
		// the item, so the reply can only be grounded through the tool.
		products: nil,
		searchByTerm: map[string][]StoreProduct{
			"tilapia": {{ID: tilapiaID, Title: "Whole Tilapia", Variants: []StoreVariant{{ID: uuid.New(), SKU: "FISH-TILA-1KG", PriceMinor: 580000}}}},
		},
	}
	provider := &fakeProvider{
		responses: []ai.Response{
			// Round 1: the model asks the server to search the live shop.
			{Provider: "openai", Model: "gpt-4o-mini", JSON: mustJSON(t, assistantDecision{
				Action:  catalogSearchAction,
				Catalog: &catalogQuery{Queries: []string{"tilapia"}},
			})},
			// Round 2: with the live result in the prompt, the model answers.
			{Provider: "openai", Model: "gpt-4o-mini", JSON: mustJSON(t, assistantDecision{
				Action:     "recommend_products",
				ReplyText:  "Yes, we have Whole Tilapia.",
				ProductIDs: []string{tilapiaID.String()},
			})},
		},
	}

	sink := NewSink(store, provider, nil, testLogger(), Config{QueueDepth: 8})
	sink.HandleEvent(context.Background(), bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.lookup.1",
			"text":                "do you have tilapia",
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink.Start(ctx)
	sink.Drain(ctx)

	if provider.callCount() != 2 {
		t.Fatalf("AI calls = %d, want 2 (look-up, then answer)", provider.callCount())
	}
	if len(store.searchTerms) < 2 {
		t.Fatalf("search calls = %d, want the first pass plus the live look-up", len(store.searchTerms))
	}
	if len(store.replies) != 1 {
		t.Fatalf("replies = %d, want 1", len(store.replies))
	}
	if len(store.replies[0].ProductIDs) != 1 || store.replies[0].ProductIDs[0] != tilapiaID {
		t.Fatalf("reply product ids = %v, want the looked-up tilapia", store.replies[0].ProductIDs)
	}
	if !strings.Contains(provider.requests[1].Prompt, "Whole Tilapia") {
		t.Fatal("second prompt must contain the live look-up result")
	}
}

func TestAssistantStopsAfterLookupLimit(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()

	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "do you have mackerel", ProviderMessageID: "wamid.lookup.limit"}},
		business:     &BusinessInfo{ID: bizID, Name: "Fish Shop", Currency: "NGN"},
		activeCount:  5,
	}
	// The model keeps asking for a new look-up and never answers.
	loop := ai.Response{Provider: "openai", Model: "gpt-4o-mini", JSON: mustJSON(t, assistantDecision{
		Action:  catalogSearchAction,
		Catalog: &catalogQuery{Queries: []string{"mackerel"}},
	})}
	provider := &fakeProvider{responses: []ai.Response{loop, loop, loop, loop, loop, loop}}

	sink := NewSink(store, provider, nil, testLogger(), Config{QueueDepth: 8})
	sink.HandleEvent(context.Background(), bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.lookup.limit",
			"text":                "do you have mackerel",
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink.Start(ctx)
	sink.Drain(ctx)

	if provider.callCount() > maxCatalogueLookups+2 {
		t.Fatalf("AI calls = %d, want at most %d", provider.callCount(), maxCatalogueLookups+2)
	}
	if len(store.handovers) != 1 {
		t.Fatalf("handovers = %d, want 1 when the model never answers", len(store.handovers))
	}
}
