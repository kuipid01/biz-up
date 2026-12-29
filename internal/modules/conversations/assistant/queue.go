package assistant

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

type replyJob struct {
	ctx               context.Context
	businessID        uuid.UUID
	conversationID    uuid.UUID
	orderID           uuid.UUID
	eventID           string
	providerMessageID string
	from              string
	text              string
	mediaType         string
	mediaURL          string
	enqueuedAt        time.Time
	providerMediaID   string
	mimeType          string
	connectionID      uuid.UUID
	turnID            uuid.UUID
	clientIDOverride  string
}

// Sink consumes "message.received" outbox events asynchronously so AI store
// scanning and model calls never block the workflow dispatcher or webhooks.
type Sink struct {
	store             Store
	provider          ai.Provider
	meter             UsageMeter
	logger            *slog.Logger
	cfg               Config
	queue             chan replyJob
	inflight          atomic.Int64
	now               func() time.Time
	conversationLocks sync.Map
	mediaResolver     func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string, string, string, string, string) (*ResolvedMedia, error)
	gate              *ProviderGate
	metrics           *PipelineMetrics
}

// SetProviderGate installs the shared Gemini rate-limit and concurrency gate.
func (s *Sink) SetProviderGate(gate *ProviderGate) {
	s.gate = gate
}

// callModel runs one provider call through the shared gate.
func (s *Sink) callModel(ctx context.Context, req ai.Request) (ai.Response, error) {
	reservation := uuid.Nil
	if s.gate != nil {
		estimated := int64(len(req.Prompt)/4) + 1
		for _, image := range req.Images {
			estimated += int64(len(image.Data)) / 4
		}
		for _, audio := range req.Audio {
			estimated += int64(len(audio.Data)) / 4
		}
		reservation, err := s.gate.AcquireReservation(ctx, estimated)
		if err != nil {
			return ai.Response{}, err
		}
		defer s.gate.ReleaseReservation(reservation)
	}
	response, err := s.provider.GenerateStructured(ctx, req)
	if s.gate != nil {
		if s.gate.db != nil {
			s.gate.ReconcileReservation(context.WithoutCancel(ctx), reservation, int64(response.Usage.InputTokens))
		}
		err = s.gate.ObserveResult(err)
	}
	return response, err
}

// ResolvedMedia is provider-neutral audio/image bytes ready for Gemini.
// It carries no provider credentials or provider-specific URLs.
type ResolvedMedia struct {
	MIME string
	Data []byte
	URL  string
}

// SetMediaResolver installs the integration-layer media resolver. The assistant
// never learns WhatsApp or Twilio credential or download details.
func (s *Sink) SetMediaResolver(resolver func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string, string, string, string, string) (*ResolvedMedia, error)) {
	s.mediaResolver = resolver
}

// NewSink builds an AI assistant sink. A nil provider defaults to
// ai.Unavailable{} so inbound events are safely skipped instead of panicking.
func NewSink(store Store, provider ai.Provider, meter UsageMeter, logger *slog.Logger, cfg ...Config) *Sink {
	if provider == nil {
		provider = ai.Unavailable{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	resolved := Config{}.withDefaults()
	if len(cfg) > 0 {
		resolved = cfg[0].withDefaults()
	}
	return &Sink{
		store:    store,
		provider: provider,
		meter:    meter,
		logger:   logger,
		cfg:      resolved,
		queue:    make(chan replyJob, resolved.QueueDepth),
		now:      func() time.Time { return time.Now().UTC() },
		metrics:  &PipelineMetrics{},
	}
}

// Available reports whether a real AI provider is configured on this server.
func (s *Sink) Available() bool {
	if s == nil || s.provider == nil {
		return false
	}
	_, unavailable := s.provider.(ai.Unavailable)
	return !unavailable
}

// Start launches the bounded worker pool that processes queued assistant jobs
// until ctx is cancelled.
func (s *Sink) Start(ctx context.Context) {
	if s == nil || s.queue == nil {
		return
	}
	s.logger.Info("AI conversation assistant workers started",
		"event", "assistant.workers.started",
		"workers", s.cfg.Workers,
		"queue_depth", s.cfg.QueueDepth,
		"ai_available", s.Available(),
	)

	var wg sync.WaitGroup
	for workerID := 1; workerID <= s.cfg.Workers; workerID++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job, ok := <-s.queue:
					if !ok {
						return
					}
					// inflight was incremented by the enqueuer before sending to s.queue
					// so Drain() never observes a zero window between dequeue and start.
					s.processJob(context.WithoutCancel(job.ctx), id, job)
					s.inflight.Add(-1)
				}
			}
		}(workerID)
	}
	go func() {
		<-ctx.Done()
		wg.Wait()
	}()
}

// HandleEvent is registered as a workflow event observer. It inspects
// "message.received" events and enqueues eligible messages without blocking.
func (s *Sink) HandleEvent(ctx context.Context, businessID uuid.UUID, eventType string, payload map[string]any) {
	if s == nil {
		return
	}

	// Payment confirmations do not need the model, but they must not block the
	// dispatcher loop either, so they ride the same bounded worker queue.
	if eventType == "order.paid" {
		s.enqueuePaidOrder(ctx, businessID, payload)
		return
	}
	if eventType != "message.received" {
		return
	}

	log := observability.FromContext(ctx).With(
		"service", "assistant",
		"business_id", businessID.String(),
	)

	// Do not double-reply if an explicit workflow already matched this message.
	if matched, ok := intValue(payload["workflows_matched"]); ok && matched > 0 {
		log.Info("AI assistant skipped: message already matched a workflow",
			"event", "assistant.event.skipped",
			"reason", "workflow_matched",
			"workflows_matched", matched,
		)
		return
	}

	if !s.Available() {
		log.Debug("AI assistant skipped: AI provider is not configured",
			"event", "assistant.event.skipped",
			"reason", "ai_unavailable",
		)
		return
	}

	msgMap, _ := payload["message"].(map[string]any)
	if msgMap == nil {
		log.Warn("AI assistant skipped: event missing message payload",
			"event", "assistant.event.skipped",
			"reason", "missing_message_payload",
		)
		return
	}

	convIDStr := stringValue(msgMap["conversation_id"])
	convID, err := uuid.Parse(convIDStr)
	if err != nil || convID == uuid.Nil {
		log.Warn("AI assistant skipped: missing or invalid conversation_id",
			"event", "assistant.event.skipped",
			"reason", "invalid_conversation_id",
		)
		return
	}

	job := replyJob{
		ctx:               ctx,
		businessID:        businessID,
		conversationID:    convID,
		eventID:           stringValue(payload["event_id"]),
		providerMessageID: stringValue(msgMap["provider_message_id"]),
		from:              stringValue(msgMap["from"]),
		text:              stringValue(msgMap["text"]),
		mediaType:         stringValue(msgMap["media_type"]),
		mediaURL:          stringValue(msgMap["media_url"]),
		enqueuedAt:        s.now(),
	}

	if s.queue == nil {
		s.processJob(ctx, 0, job)
		return
	}

	s.inflight.Add(1)
	select {
	case s.queue <- job:
		log.Info("AI assistant job enqueued",
			"event", "assistant.job.enqueued",
			"conversation_id", convID.String(),
			"provider_message_id", job.providerMessageID,
			"queue_len", len(s.queue),
		)
		return
	default:
	}

	// Queue is momentarily full: give the dispatcher a bounded budget before
	// dropping so a spike in AI traffic never stalls order/payment events.
	timer := time.NewTimer(s.cfg.EnqueueBudget)
	defer timer.Stop()
	select {
	case s.queue <- job:
		log.Info("AI assistant job enqueued after wait",
			"event", "assistant.job.enqueued",
			"conversation_id", convID.String(),
			"provider_message_id", job.providerMessageID,
		)
	case <-timer.C:
		s.inflight.Add(-1)
		log.Error("AI assistant job dropped: worker queue is full",
			"event", "assistant.job.dropped",
			"conversation_id", convID.String(),
			"provider_message_id", job.providerMessageID,
		)
	}
}

// enqueuePaidOrder queues a post-payment confirmation for one order.
func (s *Sink) enqueuePaidOrder(ctx context.Context, businessID uuid.UUID, payload map[string]any) {
	orderMap, _ := payload["order"].(map[string]any)
	orderID, err := uuid.Parse(stringValue(orderMap["id"]))
	if err != nil || orderID == uuid.Nil {
		return
	}

	job := replyJob{ctx: ctx, businessID: businessID, orderID: orderID, enqueuedAt: s.now()}
	if s.queue == nil {
		s.processJob(ctx, 0, job)
		return
	}

	s.inflight.Add(1)
	select {
	case s.queue <- job:
		return
	default:
	}
	timer := time.NewTimer(s.cfg.EnqueueBudget)
	defer timer.Stop()
	select {
	case s.queue <- job:
	case <-timer.C:
		s.inflight.Add(-1)
		s.logger.Error("paid order notification dropped: worker queue is full",
			"event", "assistant.paid.dropped",
			"order_id", orderID.String(),
		)
	}
}

// HandleBackgroundJob executes an assistant operation from a durable
// PostgreSQL job. It intentionally bypasses the in-memory queue.
func (s *Sink) HandleBackgroundJob(ctx context.Context, businessID uuid.UUID, payload map[string]any) error {
	eventType, _ := payload["_background_event_type"].(string)
	if eventType == "order.paid" {
		orderMap, _ := payload["order"].(map[string]any)
		orderID, err := uuid.Parse(stringValue(orderMap["id"]))
		if err != nil || orderID == uuid.Nil {
			return fmt.Errorf("durable paid-order job missing order id")
		}
		s.processPaidOrder(ctx, 0, replyJob{
			ctx: ctx, businessID: businessID, orderID: orderID, enqueuedAt: s.now(),
		})
		return nil
	}
	if eventType != "message.received" {
		return nil
	}
	if matched, ok := intValue(payload["workflows_matched"]); ok && matched > 0 {
		return nil
	}
	msgMap, _ := payload["message"].(map[string]any)
	if msgMap == nil {
		return fmt.Errorf("durable assistant job missing message payload")
	}
	conversationID, err := uuid.Parse(stringValue(msgMap["conversation_id"]))
	if err != nil || conversationID == uuid.Nil {
		return fmt.Errorf("durable assistant job missing conversation id")
	}
	connectionID, _ := uuid.Parse(stringValue(msgMap["connection_id"]))
	s.processJob(ctx, 0, replyJob{
		ctx: ctx, businessID: businessID, conversationID: conversationID,
		connectionID:      connectionID,
		eventID:           stringValue(payload["event_id"]),
		providerMessageID: stringValue(msgMap["provider_message_id"]),
		providerMediaID:   stringValue(msgMap["provider_media_id"]),
		from:              stringValue(msgMap["from"]),
		text:              stringValue(msgMap["text"]),
		mediaType:         stringValue(msgMap["media_type"]),
		mediaURL:          stringValue(msgMap["media_url"]),
		mimeType:          stringValue(msgMap["mime_type"]),
		enqueuedAt:        s.now(),
	})
	return nil
}

// Drain waits until all queued and in-flight jobs finish (useful in tests).
func (s *Sink) Drain(ctx context.Context) {
	if s == nil || s.queue == nil {
		return
	}
	for {
		if len(s.queue) == 0 && s.inflight.Load() == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func stringValue(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}
