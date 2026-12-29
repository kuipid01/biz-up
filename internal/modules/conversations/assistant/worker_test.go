package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

type fakeProvider struct {
	mu        sync.Mutex
	responses []ai.Response
	requests  []ai.Request
	err       error
	// errCount limits the error to the first N calls; 0 with err set means
	// every call fails.
	errCount int
}

func (f *fakeProvider) GenerateStructured(_ context.Context, req ai.Request) (ai.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	if f.err != nil && (f.errCount == 0 || len(f.requests) <= f.errCount) {
		return ai.Response{}, f.err
	}
	idx := len(f.requests) - 1
	if idx >= len(f.responses) {
		return f.responses[len(f.responses)-1], nil
	}
	return f.responses[idx], nil
}

func (f *fakeProvider) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

type fakeMeter struct {
	mu      sync.Mutex
	records []ai.Response
}

func (m *fakeMeter) RecordAIUsage(_ context.Context, _ uuid.UUID, response ai.Response, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records = append(m.records, response)
	return nil
}

func (m *fakeMeter) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.records)
}

type fakeStore struct {
	mu             sync.Mutex
	conv           *ConversationInfo
	seenClientID   map[string]bool
	history        []ChatMessage
	business       *BusinessInfo
	activeCount    int64
	activeCountErr error
	products       []StoreProduct
	// searchByTerm, when set, returns the listed products for a matching term
	// so a test can prove the live look-up changes the result.
	searchByTerm map[string][]StoreProduct
	searchTerms  [][]string
	replies      []ReplyRequest
	handovers    []HandoverRequest
	orderContext *OrderContext
	cartUpdates  []CartUpdateRequest
	checkouts    []CheckoutRequest
}

func (s *fakeStore) GetConversation(_ context.Context, _, _ uuid.UUID) (*ConversationInfo, error) {
	return s.conv, nil
}

func (s *fakeStore) HasMessageByClientID(_ context.Context, _ uuid.UUID, clientID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seenClientID[clientID], nil
}

func (s *fakeStore) ListRecentMessages(_ context.Context, _ uuid.UUID, _ int) ([]ChatMessage, error) {
	return s.history, nil
}

func (s *fakeStore) GetBusiness(_ context.Context, _ uuid.UUID) (*BusinessInfo, error) {
	return s.business, nil
}

func (s *fakeStore) CountActiveProducts(_ context.Context, _ uuid.UUID) (int64, error) {
	if s.activeCountErr != nil {
		return 0, s.activeCountErr
	}
	return s.activeCount, nil
}

func (s *fakeStore) SearchActiveProducts(_ context.Context, _ uuid.UUID, terms []string, _ int) ([]StoreProduct, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searchTerms = append(s.searchTerms, terms)
	if len(s.searchByTerm) > 0 {
		for _, term := range terms {
			if found, ok := s.searchByTerm[strings.ToLower(strings.TrimSpace(term))]; ok {
				return found, nil
			}
		}
		return nil, nil
	}
	return s.products, nil
}

func (s *fakeStore) LoadOrderContext(_ context.Context, _, _ uuid.UUID) (*OrderContext, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.orderContext, nil
}

func (s *fakeStore) ApplyCart(_ context.Context, req CartUpdateRequest) (*OrderContext, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cartUpdates = append(s.cartUpdates, req)
	return s.orderContext, nil
}

func (s *fakeStore) ConfirmPaidOrder(_ context.Context, _, _ uuid.UUID) error {
	return nil
}

func (s *fakeStore) NegotiatePrice(_ context.Context, _ NegotiateRequest) (*NegotiateResult, error) {
	return &NegotiateResult{Message: "negotiated", Context: s.orderContext}, nil
}

func (s *fakeStore) Checkout(_ context.Context, req CheckoutRequest) (*CheckoutResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkouts = append(s.checkouts, req)
	return &CheckoutResult{Message: "checkout", Context: s.orderContext}, nil
}

func (s *fakeStore) SendAssistantReply(_ context.Context, req ReplyRequest) (*ReplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies = append(s.replies, req)
	if s.seenClientID != nil && req.ClientID != "" {
		s.seenClientID[req.ClientID] = true
	}
	return &ReplyResult{
		MessageID:         uuid.New(),
		ProviderMessageID: "wamid.reply.1",
		ProductCardsSent:  len(req.ProductIDs),
	}, nil
}

func (s *fakeStore) HandoverToHuman(_ context.Context, req HandoverRequest) (*ReplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handovers = append(s.handovers, req)
	return &ReplyResult{
		MessageID:         uuid.New(),
		ProviderMessageID: "wamid.handover.1",
	}, nil
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return raw
}

func TestAssistantLargeCatalogueScansStoreAndReplies(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	shirtID := uuid.New()
	fakeID := uuid.New()

	store := &fakeStore{
		conv: &ConversationInfo{
			ID:           convID,
			BusinessID:   bizID,
			Channel:      "whatsapp",
			Status:       "assistant",
			CustomerName: "Ada Obi",
		},
		seenClientID: map[string]bool{},
		history: []ChatMessage{
			{SenderRole: "customer", Text: "i need black shirt", ProviderMessageID: "wamid.in.1"},
		},
		business:    &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount: 120,
		products: []StoreProduct{
			{
				ID:    shirtID,
				Title: "Classic Cotton Tee",
				URL:   "https://store.example/p/" + shirtID.String(),
				Variants: []StoreVariant{
					{SKU: "TEE-BLK-L", PriceMinor: 1500000, Options: map[string]any{"color": "black", "size": "L"}},
				},
			},
		},
	}

	provider := &fakeProvider{
		responses: []ai.Response{
			{
				Provider: "gemini",
				Model:    "gemini-flash",
				Usage:    ai.Usage{InputTokens: 100, OutputTokens: 20},
				JSON: mustJSON(t, intentPlan{
					Intent:      "product_search",
					NeedsStore:  true,
					SearchTerms: []string{"black", "shirt"},
				}),
			},
			{
				Provider: "gemini",
				Model:    "gemini-flash",
				Usage:    ai.Usage{InputTokens: 300, OutputTokens: 60},
				JSON: mustJSON(t, assistantDecision{
					Action:     "recommend_products",
					ReplyText:  "Yes! We have the Classic Cotton Tee in Black (L) for NGN 15,000.00.",
					ProductIDs: []string{shirtID.String(), fakeID.String()},
				}),
			},
		},
	}
	meter := &fakeMeter{}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sink := NewSink(store, provider, meter, testLogger(), Config{Workers: 1, QueueDepth: 16})
	sink.Start(ctx)

	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"event_id":          uuid.NewString(),
		"workflows_matched": 0,
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.in.1",
			"from":                "+2348012345678",
			"text":                "i need black shirt",
		},
	})
	sink.Drain(ctx)

	if provider.callCount() != 2 {
		t.Fatalf("expected 2 AI calls (intent + reply), got %d", provider.callCount())
	}
	if meter.count() != 2 {
		t.Fatalf("expected 2 billed AI calls, got %d", meter.count())
	}
	if len(store.searchTerms) != 1 || len(store.searchTerms[0]) < 2 {
		t.Fatalf("expected targeted search terms, got %#v", store.searchTerms)
	}
	if len(store.replies) != 1 {
		t.Fatalf("expected 1 assistant reply, got %d", len(store.replies))
	}
	reply := store.replies[0]
	if reply.ClientID != "assistant:wamid.in.1" {
		t.Fatalf("unexpected client_id %q", reply.ClientID)
	}
	if len(reply.ProductIDs) != 1 || reply.ProductIDs[0] != shirtID {
		t.Fatalf("expected hallucinated product ID filtered out, got %#v", reply.ProductIDs)
	}
}

func TestAssistantCheckoutWithoutNameAsksOnceAndSkipsCheckout(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()

	store := &fakeStore{
		conv: &ConversationInfo{
			ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant",
			CustomerNameKnown: false,
		},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "i want to pay", ProviderMessageID: "wamid.name.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "Shop", Currency: "NGN"},
		activeCount:  5,
		orderContext: &OrderContext{},
	}
	provider := &fakeProvider{
		responses: []ai.Response{{
			Provider: "openai",
			Model:    "gpt-4o-mini",
			JSON: mustJSON(t, assistantDecision{
				Action:   "start_checkout",
				Checkout: &checkoutIntent{Method: "cod"},
			}),
		}},
	}

	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.name.1",
			"text":                "i want to pay",
		},
	})
	sink.Drain(ctx)

	if len(store.checkouts) != 0 {
		t.Fatalf("checkout must not run without a name, got %#v", store.checkouts)
	}
	if len(store.replies) != 1 || !strings.Contains(store.replies[0].Text, "may I have your name") {
		t.Fatalf("expected one name prompt reply, got %#v", store.replies)
	}
}

func TestAssistantCheckoutWithCollectedNamePassesItThrough(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()

	store := &fakeStore{
		conv: &ConversationInfo{
			ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant",
			CustomerNameKnown: false,
		},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "my name is Tunde Bakare", ProviderMessageID: "wamid.name.2"}},
		business:     &BusinessInfo{ID: bizID, Name: "Shop", Currency: "NGN"},
		activeCount:  5,
		orderContext: &OrderContext{},
	}
	provider := &fakeProvider{
		responses: []ai.Response{{
			Provider: "openai",
			Model:    "gpt-4o-mini",
			JSON: mustJSON(t, assistantDecision{
				Action:       "start_checkout",
				Checkout:     &checkoutIntent{Method: "cod"},
				CustomerName: "Tunde Bakare",
			}),
		}},
	}

	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.name.2",
			"text":                "my name is Tunde Bakare",
		},
	})
	sink.Drain(ctx)

	if len(store.checkouts) != 1 || store.checkouts[0].CustomerName != "Tunde Bakare" {
		t.Fatalf("expected checkout with collected name, got %#v", store.checkouts)
	}
}

func TestAssistantSmallCatalogueSkipsIntentStep(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	shirtID := uuid.New()

	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "i need black shirt", ProviderMessageID: "wamid.small.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "Small Shop", Currency: "NGN"},
		activeCount:  5,
		products:     []StoreProduct{{ID: shirtID, Title: "Black Shirt"}},
	}
	provider := &fakeProvider{
		responses: []ai.Response{{
			Provider: "openai",
			Model:    "gpt-4o-mini",
			JSON: mustJSON(t, assistantDecision{
				Action:     "recommend_products",
				ReplyText:  "We have Black Shirt available.",
				ProductIDs: []string{shirtID.String()},
			}),
		}},
	}

	sink := NewSink(store, provider, nil, testLogger(), Config{QueueDepth: 8})
	sink.HandleEvent(context.Background(), bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.small.1",
			"text":                "i need black shirt",
		},
	})
	// Without Start(), HandleEvent still works synchronously only if queue is nil;
	// start workers here to process the buffered job.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink.Start(ctx)
	sink.Drain(ctx)

	if provider.callCount() != 1 {
		t.Fatalf("expected 1 AI call for small catalogue, got %d", provider.callCount())
	}
	if len(store.replies) != 1 {
		t.Fatalf("expected 1 reply, got %d", len(store.replies))
	}
}

func TestAssistantSkipsNonAssistantAndWorkflowMatched(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()

	for _, status := range []string{"you", "needs_human", "closed"} {
		store := &fakeStore{
			conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: status},
			seenClientID: map[string]bool{},
		}
		provider := &fakeProvider{
			responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{Action: "reply", ReplyText: "hi"})}},
		}
		ctx, cancel := context.WithCancel(context.Background())
		sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
		sink.Start(ctx)
		sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
			"message": map[string]any{
				"conversation_id":     convID.String(),
				"provider_message_id": "wamid.status." + status,
				"text":                "hello",
			},
		})
		sink.Drain(ctx)
		cancel()

		if provider.callCount() != 0 || len(store.replies) != 0 {
			t.Fatalf("status %q must not trigger AI reply", status)
		}
	}

	// Verify workflow-matched skip
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
	}
	provider := &fakeProvider{
		responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{Action: "reply", ReplyText: "hi"})}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"workflows_matched": 1,
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.wf.1",
			"text":                "hello",
		},
	})
	sink.Drain(ctx)
	if provider.callCount() != 0 {
		t.Fatalf("expected AI to skip when workflows_matched > 0")
	}
}

func TestAssistantIdempotencyAndBurstGuard(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()

	// 1. Already answered client_id
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{"assistant:wamid.dup.1": true},
	}
	provider := &fakeProvider{
		responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{Action: "reply", ReplyText: "hi"})}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.dup.1",
			"text":                "hello",
		},
	})
	sink.Drain(ctx)
	cancel()
	if provider.callCount() != 0 {
		t.Fatalf("expected duplicate message to skip AI call")
	}

	// 2. Superseded by newer customer burst message
	burstStore := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history: []ChatMessage{
			{SenderRole: "customer", Text: "hi", ProviderMessageID: "wamid.burst.1"},
			{SenderRole: "customer", Text: "i need black shirt", ProviderMessageID: "wamid.burst.2"},
		},
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	sink2 := NewSink(burstStore, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink2.Start(ctx2)
	sink2.HandleEvent(ctx2, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.burst.1",
			"text":                "hi",
		},
	})
	sink2.Drain(ctx2)
	if provider.callCount() != 0 {
		t.Fatalf("expected superseded burst message to skip AI call")
	}
}

func TestAssistantHandoverToHuman(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()

	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "I want a refund for order 123", ProviderMessageID: "wamid.refund.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  0,
	}
	provider := &fakeProvider{
		responses: []ai.Response{{
			Provider: "gemini",
			Model:    "gemini-flash",
			JSON: mustJSON(t, assistantDecision{
				Action:         "handover_human",
				ReplyText:      "I am connecting you with a member of our team to help with your refund.",
				HandoverReason: "Customer requested a refund.",
			}),
		}},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.refund.1",
			"text":                "I want a refund for order 123",
		},
	})
	sink.Drain(ctx)

	if len(store.replies) != 0 {
		t.Fatalf("expected no normal reply during handover, got %d", len(store.replies))
	}
	if len(store.handovers) != 1 {
		t.Fatalf("expected 1 handover, got %d", len(store.handovers))
	}
	if store.handovers[0].Reason != "Customer requested a refund." {
		t.Fatalf("unexpected handover reason: %q", store.handovers[0].Reason)
	}
}

func TestAssistantModelFailureHandsOverInsteadOfSilence(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "hello", ProviderMessageID: "wamid.fail.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  2,
	}
	provider := &fakeProvider{err: errors.New("provider timeout")}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.fail.1",
			"text":                "hello",
		},
	})
	sink.Drain(ctx)

	if len(store.replies) != 0 {
		t.Fatalf("expected no normal reply after a model failure, got %d", len(store.replies))
	}
	if len(store.handovers) != 1 {
		t.Fatalf("expected a handover instead of silence, got %d", len(store.handovers))
	}
	if store.handovers[0].ReplyText != pipelineFailureReply {
		t.Fatalf("unexpected apology text: %q", store.handovers[0].ReplyText)
	}
	if !strings.Contains(store.handovers[0].Reason, "model") {
		t.Fatalf("handover reason should name the failure, got %q", store.handovers[0].Reason)
	}
}

func TestAssistantTransientModelFailureRetriesThenReplies(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "hello", ProviderMessageID: "wamid.retry.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  1,
	}
	provider := &fakeProvider{
		err:      errors.New("provider timeout"),
		errCount: 1,
		responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{
			Action:    "reply",
			ReplyText: "Hi, welcome back.",
		})}},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.retry.1",
			"text":                "hello",
		},
	})
	sink.Drain(ctx)

	if provider.callCount() != 2 {
		t.Fatalf("expected one retry after a transient failure, got %d model calls", provider.callCount())
	}
	if len(store.handovers) != 0 {
		t.Fatalf("a retried model failure must not hand over, got %d handovers", len(store.handovers))
	}
	if len(store.replies) != 1 || store.replies[0].Text != "Hi, welcome back." {
		t.Fatalf("expected the retried reply, got %v", store.replies)
	}
}

func TestAssistantStoreScanFailureHandsOver(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	store := &fakeStore{
		conv:           &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID:   map[string]bool{},
		history:        []ChatMessage{{SenderRole: "customer", Text: "hello", ProviderMessageID: "wamid.scan.1"}},
		business:       &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCountErr: errors.New("catalogue unavailable"),
	}
	provider := &fakeProvider{responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{Action: "reply", ReplyText: "hi"})}}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.scan.1",
			"text":                "hello",
		},
	})
	sink.Drain(ctx)

	if len(store.handovers) != 1 {
		t.Fatalf("expected a handover after a store scan failure, got %d", len(store.handovers))
	}
	if provider.callCount() != 0 {
		t.Fatalf("model must not be called when the catalogue cannot load, got %d calls", provider.callCount())
	}
}

func TestAssistantUnverifiedPriceReplyIsHandedOver(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	teeID := uuid.New()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "can you do 9k?", ProviderMessageID: "wamid.price.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  1,
		products: []StoreProduct{{
			ID:       teeID,
			Title:    "Classic Tee",
			Variants: []StoreVariant{{SKU: "TEE-BLK-L", PriceMinor: 1500000}},
		}},
	}
	provider := &fakeProvider{responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{
		Action:     "reply",
		ReplyText:  "Sure, I can do NGN 9,000.00 for the Classic Tee.",
		ProductIDs: []string{teeID.String()},
	})}}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.price.1",
			"text":                "can you do 9k?",
		},
	})
	sink.Drain(ctx)

	if len(store.replies) != 0 {
		t.Fatalf("unverified price reply must not be sent, got %d replies", len(store.replies))
	}
	if len(store.handovers) != 1 {
		t.Fatalf("expected a handover for the unverified price, got %d", len(store.handovers))
	}
	if store.handovers[0].ReplyText != unverifiedClaimHandoverText {
		t.Fatalf("unexpected replacement text: %q", store.handovers[0].ReplyText)
	}
	if !strings.Contains(store.handovers[0].Reason, "unverified claims") {
		t.Fatalf("handover reason should record the blocked claim, got %q", store.handovers[0].Reason)
	}
}

func TestAssistantHandoverKeepsReasonButReplacesUnverifiedText(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "where is my order?", ProviderMessageID: "wamid.where.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  1,
	}
	provider := &fakeProvider{responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{
		Action:         "handover_human",
		ReplyText:      "Your order has shipped and will arrive tomorrow.",
		HandoverReason: "Customer asked about a delivery.",
	})}}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.Start(ctx)
	sink.HandleEvent(ctx, bizID, "message.received", map[string]any{
		"message": map[string]any{
			"conversation_id":     convID.String(),
			"provider_message_id": "wamid.where.1",
			"text":                "where is my order?",
		},
	})
	sink.Drain(ctx)

	if len(store.handovers) != 1 {
		t.Fatalf("expected one handover, got %d", len(store.handovers))
	}
	if store.handovers[0].ReplyText != unverifiedClaimHandoverText {
		t.Fatalf("unverified handover text should be replaced, got %q", store.handovers[0].ReplyText)
	}
	if store.handovers[0].Reason != "Customer asked about a delivery." {
		t.Fatalf("handover reason should be preserved, got %q", store.handovers[0].Reason)
	}
}
