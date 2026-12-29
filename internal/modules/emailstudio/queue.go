package emailstudio

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
)

// DeliveryStore is the subset of persistence the send path needs. It is an
// interface so the path can be tested without a database; *Repository is the
// only production implementation.
type DeliveryStore interface {
	GetAutomation(ctx context.Context, businessID uuid.UUID, eventKey string) (*Automation, error)
	LoadOrderContext(ctx context.Context, businessID, orderID uuid.UUID) (*OrderEmailContext, error)
	GetTemplate(ctx context.Context, businessID, templateID uuid.UUID) (*Template, error)
	PublishedVersion(ctx context.Context, templateID uuid.UUID, version int) (*TemplateVersion, error)
	GetSettings(ctx context.Context, businessID uuid.UUID) (*Settings, error)
	CreateSendIfAbsent(ctx context.Context, send *Send) (bool, error)
	MarkSendAccepted(ctx context.Context, sendID uuid.UUID, messageID string) error
	MarkSendFailed(ctx context.Context, sendID uuid.UUID, status, reason string) error
	GetSend(ctx context.Context, businessID, sendID uuid.UUID) (*Send, error)
	BusinessName(ctx context.Context, businessID uuid.UUID) (string, error)
	MerchantEmail(ctx context.Context, businessID uuid.UUID) (string, error)
}

type deliveryJob struct {
	ctx        context.Context
	businessID uuid.UUID
	eventType  string
	payload    map[string]any
}

const (
	deliveryQueueDepth = 256
	deliveryWorkers    = 2
	// enqueueBudget is how long the dispatcher may wait for room before the
	// event is reported as dropped. It bounds the pause a full queue can add
	// to workflow processing.
	enqueueBudget = 2 * time.Second
)

// Start runs the delivery workers until ctx is cancelled. Sends happen here,
// never on the dispatcher goroutine, so a slow provider cannot delay workflow
// processing. The job context keeps its values but ignores cancellation, so an
// email already being sent is not severed half way through shutdown.
func (s *Service) Start(ctx context.Context) {
	if s.queue == nil {
		return
	}
	var wg sync.WaitGroup
	for worker := 0; worker < deliveryWorkers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job, ok := <-s.queue:
					if !ok {
						return
					}
					s.inflight.Add(1)
					s.processEvent(context.WithoutCancel(job.ctx), job.businessID, job.eventType, job.payload)
					s.inflight.Add(-1)
				}
			}
		}()
	}
	go func() {
		<-ctx.Done()
		wg.Wait()
	}()
}

// HandleEvent enqueues work for the delivery workers. It is called by the
// workflow outbox observer and returns immediately in the normal case.
func (s *Service) HandleEvent(ctx context.Context, businessID uuid.UUID, eventType string, payload map[string]any) {
	if s.queue == nil {
		// No workers (a test or a misconfigured process): do the work inline
		// rather than losing it.
		s.processEvent(ctx, businessID, eventType, payload)
		return
	}
	job := deliveryJob{ctx: ctx, businessID: businessID, eventType: eventType, payload: payload}
	select {
	case s.queue <- job:
		return
	default:
	}
	timer := time.NewTimer(enqueueBudget)
	defer timer.Stop()
	select {
	case s.queue <- job:
	case <-timer.C:
		s.logger.Error("email event dropped: delivery queue is full",
			"module", "emailstudio", "event_type", eventType, "business_id", businessID)
	}
}

// HandleBackgroundJob executes an email automation from a durable PostgreSQL
// job instead of the in-memory delivery queue.
func (s *Service) HandleBackgroundJob(ctx context.Context, businessID uuid.UUID, eventType string, payload map[string]any) error {
	s.processEvent(ctx, businessID, eventType, payload)
	return nil
}

// Drain waits until the queue is empty and no worker is mid-send, for tests and
// orderly shutdown. Waiting on the queue alone would return while a send is
// still being delivered and billed.
func (s *Service) Drain(ctx context.Context) {
	if s.queue == nil {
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
