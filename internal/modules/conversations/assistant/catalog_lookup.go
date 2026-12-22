package assistant

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

const (
	// maxCatalogueLookups bounds live look-ups per turn. Each one is one extra
	// model call, so three keeps latency and cost inside a WhatsApp reply.
	maxCatalogueLookups = 3
	// maxPromptProducts caps the catalogue block so a big look-up cannot flood
	// the prompt.
	maxPromptProducts = 30
	// catalogueLookupLimit is the number of products one look-up may return.
	catalogueLookupLimit = 12
)

// generateDecisionWithLookup lets the model search the live shop before it
// answers. The first decision uses the normal grounded context. When the model
// asks for a look-up (action=catalog_search) the server runs the search, adds
// the result to the prompt, and asks again. It stops after maxCatalogueLookups
// rounds or when the model writes a real reply.
func (s *Sink) generateDecisionWithLookup(
	ctx context.Context,
	log *slog.Logger,
	business *BusinessInfo,
	conv *ConversationInfo,
	history []ChatMessage,
	products []StoreProduct,
	orderCtx *OrderContext,
	latestText string,
	mediaType string,
	audio []ai.Audio,
	images []ai.Image,
) (assistantDecision, []StoreProduct, error) {
	var lookupNote string
	searched := make(map[string]bool)
	// capped marks the round after the last allowed look-up, where the model
	// must answer with what it already has.
	for round := 0; round <= maxCatalogueLookups; round++ {
		decision, err := s.generateDecision(ctx, log, business, conv, history, products, orderCtx, latestText, mediaType, audio, images, lookupNote)
		if err != nil {
			return assistantDecision{}, products, err
		}
		if decision.Action != catalogSearchAction {
			return decision, products, nil
		}
		pending := decision.Catalog
		if pending.empty() {
			// An empty look-up is a model slip. Answer with the list instead of
			// spending a round on nothing.
			log.Warn("AI assistant asked for an empty catalogue look-up",
				"event", "assistant.catalog.empty_lookup",
			)
			decision.Action = "reply"
			return decision, products, nil
		}
		key := strings.ToLower(strings.Join(pending.terms(), "|"))
		if round >= maxCatalogueLookups || searched[key] {
			// No more searches this turn. One final call with the tool disabled
			// in words keeps the answer honest.
			decision, err = s.generateDecision(ctx, log, business, conv, history, products, orderCtx, latestText, mediaType, audio, images,
				lookupNote+"\nThe look-up limit is reached. Do not use catalog_search again. Answer with the products above or ask a short clarifying question.")
			if err != nil {
				return assistantDecision{}, products, err
			}
			if decision.Action == catalogSearchAction {
				decision.Action = "handover_human"
				decision.ReplyText = "Let me check that with the store owner and come back to you here."
				decision.HandoverReason = "Assistant used the catalogue look-up limit without an answer."
			}
			return decision, products, nil
		}
		searched[key] = true

		found, err := s.lookupCatalogue(ctx, log, business.ID, pending)
		if err != nil {
			return assistantDecision{}, products, fmt.Errorf("live catalogue look-up: %w", err)
		}
		products = mergeStoreProducts(products, found)
		lookupNote = catalogueLookupNote(pending.terms(), found)
	}

	// The loop always returns above; this keeps the compiler honest.
	return assistantDecision{}, products, fmt.Errorf("catalogue look-up loop ended without a decision")
}

// lookupCatalogue runs the model's search on the live shop. Every result comes
// from the database at call time, so a new product or a new price is visible on
// the very next turn.
func (s *Sink) lookupCatalogue(
	ctx context.Context,
	log *slog.Logger,
	businessID uuid.UUID,
	query *catalogQuery,
) ([]StoreProduct, error) {
	terms := query.terms()
	if len(terms) == 0 {
		return nil, nil
	}
	found, err := s.store.SearchActiveProducts(ctx, businessID, terms, catalogueLookupLimit)
	if err != nil {
		return nil, err
	}
	log.Info("AI assistant ran a live catalogue look-up",
		"event", "assistant.catalog.lookup",
		"terms", strings.Join(terms, ", "),
		"products_found", len(found),
	)
	return found, nil
}

// mergeStoreProducts keeps the first copy of each product and stops at the
// prompt cap, so a look-up that finds the same item cannot duplicate it.
func mergeStoreProducts(existing, found []StoreProduct) []StoreProduct {
	seen := make(map[uuid.UUID]bool, len(existing)+len(found))
	out := make([]StoreProduct, 0, len(existing)+len(found))
	for _, list := range [][]StoreProduct{existing, found} {
		for _, product := range list {
			if seen[product.ID] {
				continue
			}
			seen[product.ID] = true
			out = append(out, product)
			if len(out) == maxPromptProducts {
				return out
			}
		}
	}
	return out
}

// catalogueLookupNote is the sentence the model reads after a look-up. It says
// what was searched and what came back, so a miss is never silently ignored.
func catalogueLookupNote(terms []string, found []StoreProduct) string {
	searched := strings.Join(terms, ", ")
	if len(found) == 0 {
		return fmt.Sprintf("Searched the live shop for: %s. No active product matched. Tell the customer honestly and offer a related item or a human.", observability.RedactText(searched))
	}
	titles := make([]string, 0, len(found))
	for _, product := range found {
		titles = append(titles, product.Title)
	}
	if len(titles) > 6 {
		titles = titles[:6]
	}
	return fmt.Sprintf("Searched the live shop for: %s. Found %d product(s), now listed in MATCHED STORE CATALOGUE: %s.",
		observability.RedactText(searched), len(found), observability.RedactText(strings.Join(titles, "; ")))
}
