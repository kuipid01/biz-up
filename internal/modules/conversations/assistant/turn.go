package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

// ErrStaleTurnLease means the worker no longer owns the conversation and must
// not commit its result.
var ErrStaleTurnLease = errors.New("conversation turn lease is stale")

// PermanentOutboundError marks a delivery failure that must not be retried
// (invalid recipient, closed service window without a template, and similar).
type PermanentOutboundError struct {
	Err error
}

func (e *PermanentOutboundError) Error() string {
	if e.Err == nil {
		return "permanent outbound delivery error"
	}
	return e.Err.Error()
}

func (e *PermanentOutboundError) Unwrap() error { return e.Err }

// TurnMessage is one durable inbound message included in a claimed turn.
type TurnMessage struct {
	ID                uuid.UUID
	Sequence          int64
	Text              string
	MediaType         string
	MediaURL          string
	ProviderMessageID string
}

// TurnTask is a claimed conversation turn owned by one worker.
type TurnTask struct {
	TurnID         uuid.UUID
	BusinessID     uuid.UUID
	ConversationID uuid.UUID
	WorkerID       string
	FencingToken   int64
	Attempt        int
	FirstSequence  int64
	LastSequence   int64
	Messages       []TurnMessage
}

// TurnStore is the durable conversation queue boundary. The conversations
// package implements it with PostgreSQL; tests use an in-memory fake.
type TurnStore interface {
	ClaimTurns(ctx context.Context, workerID string, limit int, lease, coalesce time.Duration, maxBatch int) ([]TurnTask, error)
	CompleteTurn(ctx context.Context, task TurnTask, result TurnResult) error
	RetryTurn(ctx context.Context, task TurnTask, errMsg string, nextAttemptAt time.Time) error
	FailTurn(ctx context.Context, task TurnTask, errMsg string) error
	ValidateTurnLease(ctx context.Context, businessID, conversationID uuid.UUID, owner string, fencingToken int64) error
}

// OutboundTask is one persisted customer-facing message ready for delivery.
type OutboundTask struct {
	ID                    uuid.UUID
	BusinessID            uuid.UUID
	ConversationID        uuid.UUID
	TurnID                *uuid.UUID
	ConversationMessageID *uuid.UUID
	ResponseSequence      int64
	Content               string
	MessageType           string
	Metadata              map[string]any
	AttemptCount          int
	CreatedAt             time.Time
}

// OutboundStore is the durable WhatsApp delivery boundary.
type OutboundStore interface {
	ClaimOutbound(ctx context.Context, workerID string, limit int, lease time.Duration) ([]OutboundTask, error)
	SendOutbound(ctx context.Context, task OutboundTask) (providerMessageID string, retryAfter time.Duration, err error)
	CompleteOutbound(ctx context.Context, task OutboundTask, workerID, providerMessageID string) error
	RetryOutbound(ctx context.Context, task OutboundTask, workerID, errMsg string, nextAttemptAt time.Time) error
	FailOutbound(ctx context.Context, task OutboundTask, workerID, errMsg string) error
}

// TurnRequest asks the assistant to run one durable turn.
type TurnRequest struct {
	TurnID            uuid.UUID
	BusinessID        uuid.UUID
	ConversationID    uuid.UUID
	WorkerID          string
	FencingToken      int64
	ClientID          string
	Text              string
	MediaType         string
	MediaURL          string
	ProviderMessageID string
}

type turnOutcome struct {
	err error
}

type turnOutcomeKey struct{}

func recordTurnOutcome(ctx context.Context, err error) bool {
	outcome, ok := ctx.Value(turnOutcomeKey{}).(*turnOutcome)
	if !ok {
		return false
	}
	if outcome.err == nil {
		outcome.err = err
	}
	return true
}

// StartPipeline launches the bounded conversation worker pool and the separate
// outbound delivery worker pool. The database is the durable queue: workers
// only poll it, so a busy or crashed in-process goroutine never loses work.
func (s *Sink) StartPipeline(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	turnStore, ok := s.store.(TurnStore)
	if !ok {
		return
	}
	runID := observability.NewID()
	s.logger.Info("Conversation pipeline workers started",
		"event", "conversation.pipeline.started",
		"conversation_workers", s.cfg.ConversationWorkers,
		"outbound_workers", s.cfg.OutboundWorkers,
		"poll_interval_ms", s.cfg.PollInterval.Milliseconds(),
		"coalesce_window_ms", s.cfg.CoalesceWindow.Milliseconds(),
		"max_batch", s.cfg.MaxBatch,
		"max_turn_attempts", s.cfg.MaxTurnAttempts,
	)
	for i := 0; i < s.cfg.ConversationWorkers; i++ {
		workerID := fmt.Sprintf("conv-%s-%d", runID, i)
		go s.runTurnWorker(ctx, turnStore, workerID)
	}
	if outboundStore, ok := s.store.(OutboundStore); ok {
		limiter := newKeyedRateLimiter(s.cfg.WhatsAppRatePerSecond)
		for i := 0; i < s.cfg.OutboundWorkers; i++ {
			workerID := fmt.Sprintf("out-%s-%d", runID, i)
			go s.runOutboundWorker(ctx, outboundStore, limiter, workerID)
		}
	}
}

func (s *Sink) runTurnWorker(ctx context.Context, store TurnStore, workerID string) {
	log := s.logger.With("service", "assistant", "worker_id", workerID)
	for {
		if ctx.Err() != nil {
			return
		}
		claimed, err := store.ClaimTurns(ctx, workerID, s.cfg.ClaimBatch, s.cfg.TurnLease, s.cfg.CoalesceWindow, s.cfg.MaxBatch)
		if err != nil {
			if ctx.Err() == nil {
				log.Error("Conversation turn claim failed",
					"event", "conversation.claim_failed",
					"error", observability.RedactText(err.Error()),
				)
			}
			claimed = nil
		}
		if len(claimed) > 0 {
			for _, task := range claimed {
				s.metrics.TurnsClaimed.Add(1)
				s.executeTurn(ctx, store, workerID, task)
			}
			continue
		}
		timer := time.NewTimer(s.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Sink) executeTurn(ctx context.Context, store TurnStore, workerID string, task TurnTask) {
	started := time.Now()
	log := s.logger.With(
		"service", "assistant",
		"worker_id", workerID,
		"business_id", task.BusinessID.String(),
		"conversation_id", task.ConversationID.String(),
		"turn_id", task.TurnID.String(),
		"fencing_token", task.FencingToken,
		"attempt", task.Attempt,
		"message_count", len(task.Messages),
	)

	result := &TurnResult{}
	runCtx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout+30*time.Second)
	runCtx = withTurnResult(runCtx, result)
	renewCtx, stopRenew := context.WithCancel(runCtx)
	defer stopRenew()
	if renewer, ok := store.(interface {
		RenewTurnLease(context.Context, uuid.UUID, uuid.UUID, string, int64, time.Duration) error
	}); ok {
		go func() {
			ticker := time.NewTicker(s.cfg.LeaseRenewInterval)
			defer ticker.Stop()
			for {
				select {
				case <-renewCtx.Done():
					return
				case <-ticker.C:
					if err := renewer.RenewTurnLease(renewCtx, task.BusinessID, task.ConversationID, task.WorkerID, task.FencingToken, s.cfg.TurnLease); err != nil {
						return
					}
				}
			}
		}()
	}
	err := s.ProcessTurn(runCtx, buildTurnRequest(task))
	cancel()

	if err == nil {
		// Turn result persistence runs on a fresh short context so a worker
		// shutdown does not lose an already generated reply. The reply and
		// outbound row commit atomically with the turn and inbound status.
		persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		cerr := store.CompleteTurn(persistCtx, task, *result)
		persistCancel()
		if cerr == nil {
			s.metrics.TurnsCompleted.Add(1)
			recordLatency(s.metrics, started)
			log.Info("Conversation turn completed",
				"event", "conversation.turn.completed",
				"duration_ms", time.Since(started).Milliseconds(),
			)
			return
		}
		if errors.Is(cerr, ErrStaleTurnLease) {
			s.metrics.TurnStale.Add(1)
			log.Warn("Conversation turn result discarded: lease was lost",
				"event", "conversation.turn.stale",
			)
			return
		}
		err = cerr
	}

	if errors.Is(err, ErrStaleTurnLease) {
		s.metrics.TurnStale.Add(1)
		log.Warn("Conversation turn abandoned: lease was lost",
			"event", "conversation.turn.stale",
			"error", observability.RedactText(err.Error()),
		)
		return
	}

	persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer persistCancel()

	if task.Attempt >= s.cfg.MaxTurnAttempts {
		s.metrics.TurnsFailed.Add(1)
		if ferr := store.FailTurn(persistCtx, task, err.Error()); ferr != nil && !errors.Is(ferr, ErrStaleTurnLease) {
			log.Error("Conversation turn could not be marked failed",
				"event", "conversation.turn.fail_persist_failed",
				"error", observability.RedactText(ferr.Error()),
			)
		}
		log.Error("Conversation turn exhausted attempts and needs attention",
			"event", "conversation.turn.dead",
			"attempts", task.Attempt,
			"error", observability.RedactText(err.Error()),
		)
		return
	}

	retryAfter, limited := IsRateLimited(err)
	wait := retryBackoff(task.Attempt, 2*time.Second)
	if limited && retryAfter > 0 {
		wait = retryAfter
	}
	nextAt := time.Now().UTC().Add(wait)
	if rerr := store.RetryTurn(persistCtx, task, err.Error(), nextAt); rerr != nil {
		if errors.Is(rerr, ErrStaleTurnLease) {
			s.metrics.TurnStale.Add(1)
		} else {
			log.Error("Conversation turn retry could not be persisted",
				"event", "conversation.turn.retry_persist_failed",
				"error", observability.RedactText(rerr.Error()),
			)
		}
		return
	}
	s.metrics.TurnsRetried.Add(1)
	log.Warn("Conversation turn scheduled for retry",
		"event", "conversation.turn.retry_scheduled",
		"rate_limited", limited,
		"retry_in_ms", wait.Milliseconds(),
		"error", observability.RedactText(err.Error()),
	)
}

func buildTurnRequest(task TurnTask) TurnRequest {
	parts := make([]string, 0, len(task.Messages))
	req := TurnRequest{
		TurnID:         task.TurnID,
		BusinessID:     task.BusinessID,
		ConversationID: task.ConversationID,
		WorkerID:       task.WorkerID,
		FencingToken:   task.FencingToken,
		ClientID:       "assistant:turn:" + task.TurnID.String(),
	}
	for _, msg := range task.Messages {
		if text := strings.TrimSpace(msg.Text); text != "" {
			parts = append(parts, text)
		}
		if msg.ProviderMessageID != "" {
			req.ProviderMessageID = msg.ProviderMessageID
		}
		if msg.MediaType != "" {
			req.MediaType = msg.MediaType
			req.MediaURL = msg.MediaURL
		}
		if msg.ProviderMessageID != "" && req.MediaType != "" {
			// Latest media-bearing message wins for media resolution.
			req.ProviderMessageID = msg.ProviderMessageID
		}
	}
	req.Text = strings.Join(parts, "\n")
	return req
}

// ProcessTurn runs the AI pipeline for one claimed turn. The durable lease is
// carried in the context so the persistence methods can reject stale writes.
func (s *Sink) ProcessTurn(ctx context.Context, req TurnRequest) error {
	outcome := &turnOutcome{}
	if turnResultFromContext(ctx) == nil {
		ctx = withTurnResult(ctx, &TurnResult{})
	}
	lease := &TurnLease{Owner: req.WorkerID, FencingToken: req.FencingToken, TurnID: req.TurnID}
	ctx = withTurnLeaseInfo(WithConversationLockHeld(ctx), lease)
	ctx = context.WithValue(ctx, turnOutcomeKey{}, outcome)
	job := replyJob{
		ctx:               ctx,
		businessID:        req.BusinessID,
		conversationID:    req.ConversationID,
		turnID:            req.TurnID,
		clientIDOverride:  req.ClientID,
		providerMessageID: req.ProviderMessageID,
		text:              req.Text,
		mediaType:         req.MediaType,
		mediaURL:          req.MediaURL,
		enqueuedAt:        s.now(),
	}
	s.processJobUnlocked(ctx, 0, job)
	if outcome.err != nil {
		return outcome.err
	}
	return nil
}

func (s *Sink) runOutboundWorker(ctx context.Context, store OutboundStore, limiter *keyedRateLimiter, workerID string) {
	log := s.logger.With("service", "assistant", "worker_id", workerID)
	for {
		if ctx.Err() != nil {
			return
		}
		claimed, err := store.ClaimOutbound(ctx, workerID, 10, s.cfg.OutboundLease)
		if err != nil {
			if ctx.Err() == nil {
				log.Error("Outbound claim failed",
					"event", "outbound.claim_failed",
					"error", observability.RedactText(err.Error()),
				)
			}
			claimed = nil
		}
		if len(claimed) > 0 {
			for _, task := range claimed {
				s.metrics.OutboundClaimed.Add(1)
				s.executeOutbound(ctx, store, limiter, workerID, task)
			}
			continue
		}
		timer := time.NewTimer(s.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Sink) executeOutbound(ctx context.Context, store OutboundStore, limiter *keyedRateLimiter, workerID string, task OutboundTask) {
	started := time.Now()
	log := s.logger.With(
		"service", "assistant",
		"worker_id", workerID,
		"business_id", task.BusinessID.String(),
		"conversation_id", task.ConversationID.String(),
		"outbound_message_id", task.ID.String(),
		"response_sequence", task.ResponseSequence,
		"attempt", task.AttemptCount,
	)
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	if err := limiter.Wait(runCtx, task.BusinessID.String()+":"+task.ConversationID.String()); err != nil {
		cancel()
		return
	}
	providerID, retryAfter, err := store.SendOutbound(runCtx, task)
	cancel()

	persistCtx, persistCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer persistCancel()

	if err == nil {
		if cerr := store.CompleteOutbound(persistCtx, task, workerID, providerID); cerr != nil {
			log.Error("Outbound completion could not be persisted",
				"event", "outbound.complete_failed",
				"error", observability.RedactText(cerr.Error()),
			)
			return
		}
		s.metrics.OutboundSent.Add(1)
		log.Info("Outbound message sent",
			"event", "outbound.sent",
			"provider_message_id", providerID,
			"duration_ms", time.Since(started).Milliseconds(),
		)
		return
	}

	var permanent *PermanentOutboundError
	isPermanent := errors.As(err, &permanent) || isPermanentSendText(err)
	if isPermanent || task.AttemptCount >= s.cfg.OutboundMaxAttempts {
		s.metrics.OutboundFailed.Add(1)
		if ferr := store.FailOutbound(persistCtx, task, workerID, err.Error()); ferr != nil {
			log.Error("Outbound failure could not be persisted",
				"event", "outbound.fail_persist_failed",
				"error", observability.RedactText(ferr.Error()),
			)
		}
		log.Error("Outbound message failed permanently",
			"event", "outbound.failed",
			"permanent", isPermanent,
			"attempts", task.AttemptCount,
			"error", observability.RedactText(err.Error()),
		)
		return
	}

	wait := retryBackoff(task.AttemptCount, 2*time.Second)
	if retryAfter > wait {
		wait = retryAfter
	}
	nextAt := time.Now().UTC().Add(wait)
	if rerr := store.RetryOutbound(persistCtx, task, workerID, err.Error(), nextAt); rerr != nil {
		log.Error("Outbound retry could not be persisted",
			"event", "outbound.retry_persist_failed",
			"error", observability.RedactText(rerr.Error()),
		)
		return
	}
	s.metrics.OutboundRetried.Add(1)
	log.Warn("Outbound message scheduled for retry",
		"event", "outbound.retry_scheduled",
		"retry_in_ms", wait.Milliseconds(),
		"error", observability.RedactText(err.Error()),
	)
}

func isPermanentSendText(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "invalid recipient"),
		strings.Contains(text, "invalid phone"),
		strings.Contains(text, "24-hour window closed"),
		strings.Contains(text, "131047"),
		strings.Contains(text, "unsupported message"),
		strings.Contains(text, "recipient phone number not valid"),
		strings.Contains(text, "conversation not found"):
		return true
	}
	if wait, ok := IsRateLimited(err); ok && wait >= 0 {
		// A 429 is always transient.
		return false
	}
	return false
}

// retryBackoff returns bounded exponential backoff with jitter.
func retryBackoff(attempt int, base time.Duration) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	shift := attempt - 1
	if shift > 5 {
		shift = 5
	}
	delay := base * time.Duration(1<<shift)
	jitterRange := int64(delay / 4)
	if jitterRange <= 0 {
		return delay
	}
	jitter := time.Duration(time.Now().UnixNano() % jitterRange)
	return delay + jitter
}

// keyedRateLimiter paces outbound sends per key (a conversation's phone
// number) without blocking other conversations.
type keyedRateLimiter struct {
	rate float64
	mu   sync.Mutex
	next map[string]time.Time
}

func newKeyedRateLimiter(perSecond float64) *keyedRateLimiter {
	return &keyedRateLimiter{rate: perSecond, next: map[string]time.Time{}}
}

func (l *keyedRateLimiter) Wait(ctx context.Context, key string) error {
	if l == nil || l.rate <= 0 {
		return nil
	}
	interval := time.Duration(float64(time.Second) / l.rate)
	l.mu.Lock()
	now := time.Now()
	at := l.next[key]
	if at.Before(now) {
		at = now
	}
	l.next[key] = at.Add(interval)
	l.mu.Unlock()
	wait := time.Until(at)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
