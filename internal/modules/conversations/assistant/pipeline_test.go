package assistant

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

type fakeTurnStore struct {
	mu        sync.Mutex
	completed []TurnTask
	retried   []TurnTask
	failed    []TurnTask
	retryAt   []time.Time
	// claimBatch controls the results returned by ClaimTurns.
	claimBatch []TurnTask
}

func (f *fakeTurnStore) ClaimTurns(context.Context, string, int, time.Duration, time.Duration, int) ([]TurnTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	batch := f.claimBatch
	f.claimBatch = nil
	return batch, nil
}

func (f *fakeTurnStore) CompleteTurn(_ context.Context, task TurnTask, _ TurnResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completed = append(f.completed, task)
	return nil
}

func (f *fakeTurnStore) RetryTurn(_ context.Context, task TurnTask, _ string, nextAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retried = append(f.retried, task)
	f.retryAt = append(f.retryAt, nextAt)
	return nil
}

func (f *fakeTurnStore) FailTurn(_ context.Context, task TurnTask, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, task)
	return nil
}

func (f *fakeTurnStore) ValidateTurnLease(context.Context, uuid.UUID, uuid.UUID, string, int64) error {
	return nil
}

type fakeOutboundStore struct {
	mu        sync.Mutex
	sendErrs  []error
	sendCalls int
	sent      []OutboundTask
	retried   []OutboundTask
	failed    []OutboundTask
}

func (f *fakeOutboundStore) ClaimOutbound(context.Context, string, int, time.Duration) ([]OutboundTask, error) {
	return nil, nil
}

func (f *fakeOutboundStore) SendOutbound(_ context.Context, task OutboundTask) (string, time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendCalls++
	if len(f.sendErrs) > 0 {
		err := f.sendErrs[0]
		f.sendErrs = f.sendErrs[1:]
		if err != nil {
			return "", 0, err
		}
	}
	return "wamid." + task.ID.String(), 0, nil
}

func (f *fakeOutboundStore) CompleteOutbound(_ context.Context, task OutboundTask, _, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, task)
	return nil
}

func (f *fakeOutboundStore) RetryOutbound(_ context.Context, task OutboundTask, _, _ string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retried = append(f.retried, task)
	return nil
}

func (f *fakeOutboundStore) FailOutbound(_ context.Context, task OutboundTask, _, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, task)
	return nil
}

func TestProviderGateSharesRateLimitCooldown(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	gate := NewProviderGate(GateConfig{
		MaxConcurrent: 2,
		Cooldown:      5 * time.Second,
		Now:           func() time.Time { return now },
	})
	if err := gate.Acquire(context.Background()); err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	gate.Release()

	limited := gate.ObserveResult(errors.New("Gemini request failed (429): retry_after=7"))
	wait, ok := IsRateLimited(limited)
	if !ok || wait != 7*time.Second {
		t.Fatalf("rate limit wait = %s ok=%v, want 7s", wait, ok)
	}
	err := gate.Acquire(context.Background())
	wait, ok = IsRateLimited(err)
	if !ok || wait <= 0 || wait > 7*time.Second {
		t.Fatalf("acquire during cooldown = %v wait=%s, want rate limit", err, wait)
	}
	now = now.Add(8 * time.Second)
	if err := gate.Acquire(context.Background()); err != nil {
		t.Fatalf("acquire after cooldown: %v", err)
	}
	gate.Release()
}

func TestGatewayProviderRoutesCallsThroughGate(t *testing.T) {
	provider := &fakeProvider{responses: []ai.Response{{
		Provider: "fake",
		Usage:    ai.Usage{InputTokens: 12, OutputTokens: 4},
	}}}
	gate := NewProviderGate(GateConfig{MaxConcurrent: 1})
	wrapped := NewGatewayProvider(provider, gate)
	response, err := wrapped.GenerateStructured(context.Background(), ai.Request{
		BusinessID: uuid.New(),
		Prompt:     "hello",
		Schema:     map[string]any{"type": "object"},
	})
	if err != nil {
		t.Fatalf("gateway provider call: %v", err)
	}
	if response.Provider != "fake" {
		t.Fatalf("provider = %q, want fake", response.Provider)
	}
	if provider.callCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.callCount())
	}
}

func TestProviderGateLimitsConcurrency(t *testing.T) {
	gate := NewProviderGate(GateConfig{MaxConcurrent: 1})
	if err := gate.Acquire(context.Background()); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	done := make(chan struct{})
	go func() {
		if err := gate.Acquire(context.Background()); err == nil {
			gate.Release()
		}
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("second acquire passed while the only slot was held")
	case <-time.After(30 * time.Millisecond):
	}
	gate.Release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("second acquire did not proceed after release")
	}
}

func TestTurnModelFailureReschedulesWithoutHandover(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	turnID := uuid.New()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  1,
	}
	provider := &fakeProvider{err: errors.New("Gemini request failed (429): retry_after=3")}
	gate := NewProviderGate(GateConfig{MaxConcurrent: 4, Cooldown: 3 * time.Second})
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})
	sink.SetProviderGate(gate)

	err := sink.ProcessTurn(context.Background(), TurnRequest{
		TurnID: turnID, BusinessID: bizID, ConversationID: convID,
		WorkerID: "worker-1", FencingToken: 3,
		ClientID: "assistant:turn:" + turnID.String(),
		Text:     "hello",
	})
	if err == nil {
		t.Fatal("expected the rate-limited turn to return an error for rescheduling")
	}
	if wait, ok := IsRateLimited(err); !ok || wait != 3*time.Second {
		t.Fatalf("turn error = %v wait=%s, want rate limit 3s", err, wait)
	}
	if len(store.handovers) != 0 {
		t.Fatalf("rate-limited turn created %d handovers, want 0", len(store.handovers))
	}
	if len(store.replies) != 0 {
		t.Fatalf("rate-limited turn created %d replies, want 0", len(store.replies))
	}
	if provider.callCount() != 1 {
		t.Fatalf("rate-limited turn made %d model calls, want 1 (no local retry)", provider.callCount())
	}
	if gate.Snapshot().RateLimitedTotal != 1 {
		t.Fatalf("gate did not record the rate limit: %+v", gate.Snapshot())
	}
}

func TestTurnCoalescesMessagesIntoOneReply(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	turnID := uuid.New()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		history:      []ChatMessage{{SenderRole: "customer", Text: "hello", ProviderMessageID: "wamid.1"}},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  1,
	}
	provider := &fakeProvider{responses: []ai.Response{{JSON: mustJSON(t, assistantDecision{
		Action:    "reply",
		ReplyText: "Added two bags of rice and coke.",
	})}}}
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8})

	err := sink.ProcessTurn(context.Background(), TurnRequest{
		TurnID: turnID, BusinessID: bizID, ConversationID: convID,
		WorkerID: "worker-1", FencingToken: 1,
		ClientID: "assistant:turn:" + turnID.String(),
		Text:     "I need rice\nAdd two bags\nAlso add coke",
	})
	if err != nil {
		t.Fatalf("process turn: %v", err)
	}
	if len(store.replies) != 1 {
		t.Fatalf("expected one reply for the coalesced turn, got %d", len(store.replies))
	}
	if store.replies[0].ClientID != "assistant:turn:"+turnID.String() {
		t.Fatalf("reply client id = %q", store.replies[0].ClientID)
	}
	if len(store.handovers) != 0 {
		t.Fatalf("unexpected handover: %+v", store.handovers)
	}
}

func TestExecuteTurnSchedulesRetryThenFailsAfterMaxAttempts(t *testing.T) {
	bizID := uuid.New()
	convID := uuid.New()
	store := &fakeStore{
		conv:         &ConversationInfo{ID: convID, BusinessID: bizID, Channel: "whatsapp", Status: "assistant"},
		seenClientID: map[string]bool{},
		business:     &BusinessInfo{ID: bizID, Name: "TeeLab", Currency: "NGN"},
		activeCount:  1,
	}
	provider := &fakeProvider{err: errors.New("provider timeout")}
	sink := NewSink(store, provider, nil, testLogger(), Config{Workers: 1, QueueDepth: 8, MaxTurnAttempts: 3})
	turns := &fakeTurnStore{}
	task := TurnTask{
		TurnID: uuid.New(), BusinessID: bizID, ConversationID: convID,
		WorkerID: "worker-1", FencingToken: 2, Attempt: 1,
		Messages: []TurnMessage{{ID: uuid.New(), Sequence: 1, Text: "hello", ProviderMessageID: "wamid.1"}},
	}
	before := time.Now()
	sink.executeTurn(context.Background(), turns, "worker-1", task)
	if len(turns.retried) != 1 {
		t.Fatalf("expected one retry, got %d", len(turns.retried))
	}
	if len(turns.failed) != 0 {
		t.Fatalf("attempt 1 must not fail permanently")
	}
	if !turns.retryAt[0].After(before.Add(500 * time.Millisecond)) {
		t.Fatalf("retry scheduled too early: %v", turns.retryAt[0].Sub(before))
	}

	task.Attempt = 3
	sink.executeTurn(context.Background(), turns, "worker-1", task)
	if len(turns.failed) != 1 {
		t.Fatalf("expected permanent failure at max attempts, got %d", len(turns.failed))
	}
	if len(store.handovers) != 0 {
		t.Fatalf("turn failure must not hand over to a human: %d", len(store.handovers))
	}
}

func TestExecuteOutboundRetriesWithoutAICallAndFailsPermanent(t *testing.T) {
	sink := NewSink(nil, nil, nil, testLogger(), Config{Workers: 1, OutboundMaxAttempts: 3})
	outbound := &fakeOutboundStore{sendErrs: []error{errors.New("network timeout"), nil}}
	limiter := newKeyedRateLimiter(0)
	task := OutboundTask{
		ID: uuid.New(), BusinessID: uuid.New(), ConversationID: uuid.New(),
		ResponseSequence: 1, Content: "saved reply", AttemptCount: 1,
	}
	sink.executeOutbound(context.Background(), outbound, limiter, "sender-1", task)
	if len(outbound.retried) != 1 || len(outbound.sent) != 0 {
		t.Fatalf("first send failure should retry: retried=%d sent=%d", len(outbound.retried), len(outbound.sent))
	}
	task.AttemptCount = 2
	sink.executeOutbound(context.Background(), outbound, limiter, "sender-1", task)
	if len(outbound.sent) != 1 {
		t.Fatalf("second attempt should send from saved content, sent=%d", len(outbound.sent))
	}
	if outbound.sent[0].Content != "saved reply" {
		t.Fatalf("retry changed content: %q", outbound.sent[0].Content)
	}

	permanent := &fakeOutboundStore{sendErrs: []error{&PermanentOutboundError{Err: errors.New("invalid recipient")}}}
	task.AttemptCount = 1
	sink.executeOutbound(context.Background(), permanent, limiter, "sender-1", task)
	if len(permanent.failed) != 1 || len(permanent.retried) != 0 {
		t.Fatalf("permanent error must fail immediately: failed=%d retried=%d", len(permanent.failed), len(permanent.retried))
	}
}

func TestKeyedRateLimiterDoesNotBlockOtherKeys(t *testing.T) {
	limiter := newKeyedRateLimiter(1) // one per second per key
	ctx := context.Background()
	if err := limiter.Wait(ctx, "a"); err != nil {
		t.Fatalf("first wait a: %v", err)
	}
	start := time.Now()
	if err := limiter.Wait(ctx, "b"); err != nil {
		t.Fatalf("wait b: %v", err)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("key b was blocked by key a for %s", time.Since(start))
	}
	start = time.Now()
	if err := limiter.Wait(ctx, "a"); err != nil {
		t.Fatalf("second wait a: %v", err)
	}
	if time.Since(start) < 700*time.Millisecond {
		t.Fatalf("key a second send was not paced: %s", time.Since(start))
	}
}

func TestRetryBackoffIsBoundedAndIncreasing(t *testing.T) {
	prev := time.Duration(0)
	for attempt := 1; attempt <= 8; attempt++ {
		delay := retryBackoff(attempt, time.Second)
		if delay < time.Second {
			t.Fatalf("attempt %d delay = %s, want >= 1s", attempt, delay)
		}
		if attempt <= 5 && delay <= prev {
			t.Fatalf("attempt %d delay = %s did not exceed previous %s", attempt, delay, prev)
		}
		if delay > 40*time.Second {
			t.Fatalf("attempt %d delay = %s exceeds cap", attempt, delay)
		}
		prev = delay
	}
}
