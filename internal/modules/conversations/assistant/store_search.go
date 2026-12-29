package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

var stopWords = map[string]bool{
	"i": true, "me": true, "my": true, "we": true, "you": true, "your": true,
	"a": true, "an": true, "the": true, "this": true, "that": true, "these": true,
	"is": true, "are": true, "was": true, "be": true, "do": true, "does": true,
	"have": true, "has": true, "had": true, "need": true, "want": true, "buy": true,
	"looking": true, "for": true, "of": true, "in": true, "on": true, "to": true,
	"and": true, "or": true, "with": true, "please": true, "pls": true, "hi": true,
	"hello": true, "hey": true, "how": true, "much": true, "price": true, "cost": true,
	"any": true, "some": true, "got": true, "get": true, "can": true, "could": true,
}

// gatherStoreContext collects the store profile and relevant active products.
// Small catalogues are loaded completely; larger catalogues run a fast intent
// extraction pass first so we only inject matching products into the reply prompt.
func (s *Sink) gatherStoreContext(
	ctx context.Context,
	log *slog.Logger,
	businessID uuid.UUID,
	latestText string,
	history []ChatMessage,
) (*BusinessInfo, []StoreProduct, intentPlan, error) {
	business, err := s.store.GetBusiness(ctx, businessID)
	if err != nil {
		return nil, nil, intentPlan{}, fmt.Errorf("load business info: %w", err)
	}
	if business == nil {
		business = &BusinessInfo{ID: businessID, Name: "Our Store", Currency: "NGN"}
	}

	totalActive, err := s.store.CountActiveProducts(ctx, businessID)
	if err != nil {
		return business, nil, intentPlan{}, fmt.Errorf("count active products: %w", err)
	}

	log.Info("AI assistant scanning store catalogue",
		"event", "assistant.store.scan.started",
		"total_active_products", totalActive,
		"small_catalogue_threshold", s.cfg.SmallCatalogueThreshold,
	)

	if totalActive == 0 {
		log.Info("AI assistant store scan found no active products",
			"event", "assistant.store.scan.completed",
			"products_loaded", 0,
			"mode", "empty",
		)
		return business, nil, intentPlan{Intent: "general", NeedsStore: false}, nil
	}

	// Small catalogues fit cleanly inside a single prompt, guaranteeing we never
	// miss synonyms or variant attributes.
	if totalActive <= s.cfg.SmallCatalogueThreshold {
		products, err := s.store.SearchActiveProducts(ctx, businessID, nil, int(s.cfg.SmallCatalogueThreshold))
		if err != nil {
			return business, nil, intentPlan{}, fmt.Errorf("load full small catalogue: %w", err)
		}
		log.Info("AI assistant loaded full small catalogue",
			"event", "assistant.store.scan.completed",
			"products_loaded", len(products),
			"mode", "full_catalogue",
		)
		return business, products, intentPlan{Intent: "full_catalogue", NeedsStore: true}, nil
	}

	// Larger catalogues extract search keywords via Stage 1 AI (falling back to
	// deterministic tokenizing if needed) and query Postgres across products,
	// categories, and variant options/attributes.
	plan := s.extractSearchIntent(ctx, log, businessID, latestText, history)
	terms := mergeTerms(plan.SearchTerms, tokenizeFallback(latestText))

	var products []StoreProduct
	if plan.NeedsStore || len(terms) > 0 {
		products, err = s.store.SearchActiveProducts(ctx, businessID, terms, s.cfg.SearchResultLimit)
		if err != nil {
			return business, nil, plan, fmt.Errorf("search active products: %w", err)
		}
	}

	log.Info("AI assistant completed targeted store search",
		"event", "assistant.store.scan.completed",
		"intent", plan.Intent,
		"search_terms", terms,
		"products_loaded", len(products),
		"mode", "targeted_search",
	)
	return business, products, plan, nil
}

func (s *Sink) extractSearchIntent(
	ctx context.Context,
	log *slog.Logger,
	businessID uuid.UUID,
	latestText string,
	history []ChatMessage,
) intentPlan {
	var b strings.Builder
	b.WriteString("Recent conversation:\n")
	for _, msg := range history {
		fmt.Fprintf(&b, "- %s: %s\n", msg.SenderRole, msg.Text)
	}
	b.WriteString("\nLatest customer message:\n")
	b.WriteString(latestText)

	response, err := s.callModel(ctx, ai.Request{
		BusinessID:        businessID,
		SystemInstruction: `Extract the customer's shopping intent and concise product search keywords (colors, item types, brands, sizes, categories) from the latest message and chat context. Set needs_store=true whenever they ask about products, prices, availability, or recommendations.`,
		Prompt:            b.String(),
		Schema:            intentSchema(),
		Temperature:       0.1,
	})
	if err != nil {
		log.Warn("AI assistant intent extraction failed; falling back to keyword tokens",
			"event", "assistant.intent.fallback",
			"error", err.Error(),
		)
		return intentPlan{Intent: "product_search", NeedsStore: true}
	}
	s.recordUsage(ctx, log, businessID, response)

	var plan intentPlan
	if err := json.Unmarshal(response.JSON, &plan); err != nil {
		log.Warn("AI assistant intent JSON decode failed; falling back to keyword tokens",
			"event", "assistant.intent.decode_failed",
			"error", err.Error(),
		)
		return intentPlan{Intent: "product_search", NeedsStore: true}
	}
	return plan
}

func intentSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"intent": map[string]any{
				"type": "string",
				"enum": []string{"product_search", "greeting", "order_question", "human_handover", "general"},
			},
			"needs_store": map[string]any{"type": "boolean"},
			"search_terms": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
		},
		"required": []string{"intent", "needs_store", "search_terms"},
	}
}

func tokenizeFallback(text string) []string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make([]string, 0, len(words))
	seen := make(map[string]bool, len(words))
	for _, w := range words {
		if len(w) < 2 || stopWords[w] || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
		if len(out) == 6 {
			break
		}
	}
	return out
}

func mergeTerms(primary, fallback []string) []string {
	out := make([]string, 0, len(primary)+len(fallback))
	seen := make(map[string]bool)
	for _, list := range [][]string{primary, fallback} {
		for _, item := range list {
			clean := strings.TrimSpace(item)
			if clean == "" {
				continue
			}
			key := strings.ToLower(clean)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, clean)
		}
	}
	if len(out) > 8 {
		return out[:8]
	}
	return out
}
