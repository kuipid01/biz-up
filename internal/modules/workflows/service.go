package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

type Service struct {
	repo     *Repository
	deps     Deps
	safeDeps Deps
	logger   *slog.Logger
	metrics  *Metrics

	setupRefreshing sync.Map
	usageHook       func(ctx context.Context, businessID, executionID uuid.UUID, occurredAt time.Time) error
	workerCount     int
}

// SetExecutionUsageHook lets billing charge one successful execution per
// execution ID without coupling the workflow engine to the billing module.
func (s *Service) SetExecutionUsageHook(hook func(ctx context.Context, businessID, executionID uuid.UUID, occurredAt time.Time) error) {
	s.usageHook = hook
}

func NewService(repo *Repository, deps Deps, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	safe := SafeDeps{}
	if dbd, ok := deps.(*DBDeps); ok {
		safe.FindRiderFn = dbd.FindRider
	}
	return &Service{repo: repo, deps: deps, safeDeps: safe, logger: logger, metrics: NewMetrics(), workerCount: 4}
}

// SetWorkerCount bounds how many claimed events one batch processes at once.
// Values outside 1..32 keep the default so a typo cannot exhaust the DB pool.
func (s *Service) SetWorkerCount(count int) {
	if count >= 1 && count <= 32 {
		s.workerCount = count
	}
}

func (s *Service) Metrics() *Metrics { return s.metrics }

// ─── Workflow CRUD ───────────────────────────────────────────────────────────

type CreateWorkflowInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Graph       *Graph `json:"graph"`
}

type UpdateWorkflowInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Category    *string `json:"category"`
	Graph       *Graph  `json:"graph"`
}

func (s *Service) CreateWorkflow(ctx context.Context, businessID uuid.UUID, createdBy *uuid.UUID, in CreateWorkflowInput) (*Workflow, error) {
	if strings.TrimSpace(in.Name) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("workflow name is required"))
	}
	graph := Graph{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	if in.Graph != nil {
		graph = *in.Graph
	}
	graph.Normalize()
	raw, err := json.Marshal(graph)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("invalid graph: %w", err))
	}
	empty, _ := json.Marshal(Graph{Nodes: []GraphNode{}, Edges: []GraphEdge{}})
	w := &Workflow{
		BusinessID: businessID, Name: strings.TrimSpace(in.Name),
		Description: in.Description, Category: defaultString(in.Category, "general"),
		Status: StatusDraft, DraftGraph: models.JSONB(raw),
		PublishedGraph: models.JSONB(empty), Version: 1, CreatedBy: createdBy,
	}
	if err := s.repo.CreateWorkflow(ctx, w); err != nil {
		return nil, err
	}
	w.Graph = graph
	return w, nil
}

func (s *Service) ListWorkflows(ctx context.Context, businessID uuid.UUID, status string) ([]Workflow, error) {
	list, err := s.repo.ListWorkflows(ctx, businessID, status)
	if err != nil {
		return nil, err
	}
	for i := range list {
		decodeWorkflow(&list[i])
	}
	return list, nil
}

func (s *Service) GetWorkflow(ctx context.Context, businessID, workflowID uuid.UUID) (*Workflow, error) {
	w, err := s.repo.GetWorkflow(ctx, businessID, workflowID)
	if err != nil {
		return nil, err
	}
	decodeWorkflow(w)
	return w, nil
}

func (s *Service) UpdateWorkflow(ctx context.Context, businessID, workflowID uuid.UUID, in UpdateWorkflowInput) (*Workflow, error) {
	updates := map[string]any{}
	if in.Name != nil {
		if strings.TrimSpace(*in.Name) == "" {
			return nil, apperrors.Invalid(fmt.Errorf("workflow name cannot be empty"))
		}
		updates["name"] = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		updates["description"] = *in.Description
	}
	if in.Category != nil {
		updates["category"] = *in.Category
	}
	if in.Graph != nil {
		g := *in.Graph
		g.Normalize()
		raw, err := json.Marshal(g)
		if err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("invalid graph: %w", err))
		}
		updates["draft_graph"] = models.JSONB(raw)
		updates["version"] = gorm.Expr("version + 1")
	}
	w, err := s.repo.UpdateDraft(ctx, businessID, workflowID, updates)
	if err != nil {
		return nil, err
	}
	decodeWorkflow(w)
	return w, nil
}

func (s *Service) DeleteWorkflow(ctx context.Context, businessID, workflowID uuid.UUID) error {
	return s.repo.DeleteWorkflow(ctx, businessID, workflowID)
}

func (s *Service) DuplicateWorkflow(ctx context.Context, businessID, workflowID uuid.UUID, createdBy *uuid.UUID) (*Workflow, error) {
	src, err := s.GetWorkflow(ctx, businessID, workflowID)
	if err != nil {
		return nil, err
	}
	return s.CreateWorkflow(ctx, businessID, createdBy, CreateWorkflowInput{
		Name: src.Name + " (copy)", Description: src.Description,
		Category: src.Category, Graph: &src.Graph,
	})
}

// ─── Validation and publishing ───────────────────────────────────────────────

func (s *Service) Dependencies(ctx context.Context, businessID uuid.UUID) DependencyContext {
	riders, _ := s.repo.CountActiveRiders(ctx, businessID)
	providers, _ := s.repo.CountConnectedProviders(ctx, businessID)
	channels := map[string]bool{}
	var n int64
	if err := s.repo.DB().WithContext(ctx).Table("channel_connections").
		Where("business_id = ? AND status = 'connected'", businessID).Count(&n).Error; err == nil && n > 0 {
		channels["whatsapp"] = true
	}
	return DependencyContext{
		HasActiveRider:    riders > 0,
		ConnectedProvider: providers > 0,
		ConnectedChannels: channels,
	}
}

func (s *Service) Validate(ctx context.Context, businessID, workflowID uuid.UUID) (ValidationResult, error) {
	w, err := s.GetWorkflow(ctx, businessID, workflowID)
	if err != nil {
		return ValidationResult{}, err
	}
	res := ValidateGraph(w.Graph, s.Dependencies(ctx, businessID))
	if !res.Valid {
		s.metrics.ValidationFailed.Add(1)
	}
	return res, nil
}

func (s *Service) ValidateGraph(ctx context.Context, businessID uuid.UUID, g Graph) ValidationResult {
	res := ValidateGraph(g, s.Dependencies(ctx, businessID))
	if !res.Valid {
		s.metrics.ValidationFailed.Add(1)
	}
	return res
}

func (s *Service) Publish(ctx context.Context, businessID, workflowID uuid.UUID, createdBy *uuid.UUID) (*Workflow, ValidationResult, error) {
	w, err := s.GetWorkflow(ctx, businessID, workflowID)
	if err != nil {
		return nil, ValidationResult{}, err
	}
	res := ValidateGraph(w.Graph, s.Dependencies(ctx, businessID))
	if !res.Valid {
		s.metrics.ValidationFailed.Add(1)
		return nil, res, apperrors.Invalid(fmt.Errorf("workflow validation failed"))
	}
	if w.Version <= w.PublishedVersion {
		return nil, res, apperrors.Conflict(fmt.Errorf("no changes to publish"))
	}
	if err := s.repo.PublishWorkflow(ctx, businessID, workflowID, w.Version, w.Graph, createdBy); err != nil {
		return nil, res, err
	}
	out, err := s.GetWorkflow(ctx, businessID, workflowID)
	return out, res, err
}

func (s *Service) Disable(ctx context.Context, businessID, workflowID uuid.UUID) (*Workflow, error) {
	if err := s.repo.SetStatus(ctx, businessID, workflowID, StatusPaused); err != nil {
		return nil, err
	}
	return s.GetWorkflow(ctx, businessID, workflowID)
}

// ─── Execution ───────────────────────────────────────────────────────────────

func (s *Service) Test(ctx context.Context, businessID, workflowID uuid.UUID, sample map[string]any) (*Execution, error) {
	w, err := s.GetWorkflow(ctx, businessID, workflowID)
	if err != nil {
		return nil, err
	}
	if len(w.Graph.Nodes) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("workflow has no nodes to test"))
	}
	if sample == nil {
		sample = sampleOrder()
	}
	ctxMap := map[string]any{
		"business_id": businessID.String(),
		"workflow_id": workflowID.String(),
		"event_type":  "test",
		"order":       sample,
		"sample":      sample,
	}
	raw, _ := json.Marshal(ctxMap)
	exec := &Execution{
		BusinessID: businessID, WorkflowID: workflowID,
		WorkflowVersion: w.Version, TriggerType: "test", Status: ExecutionPending,
		Mode: "test", Context: models.JSONB(raw), CorrelationID: uuid.NewString(),
	}
	created, err := s.repo.CreateExecutionIfAbsent(ctx, exec)
	if err != nil {
		return nil, err
	}
	if !created {
		return nil, apperrors.Conflict(fmt.Errorf("could not create test execution"))
	}
	_ = s.runExecution(ctx, exec, w.Graph, s.safeDeps, "test")
	return s.repo.GetExecution(ctx, businessID, exec.ID)
}

// Retry re-runs a failed execution with the graph version it originally used.
func (s *Service) Retry(ctx context.Context, businessID, executionID uuid.UUID) (*Execution, error) {
	exec, err := s.repo.GetExecution(ctx, businessID, executionID)
	if err != nil {
		return nil, err
	}
	if exec.Status != ExecutionFailed {
		return nil, apperrors.Conflict(fmt.Errorf("only failed executions can be retried"))
	}
	if exec.Mode != "live" {
		return nil, apperrors.Conflict(fmt.Errorf("test executions cannot be retried; run the test again"))
	}
	version, err := s.repo.GetPublishedVersion(ctx, businessID, exec.WorkflowID, exec.WorkflowVersion)
	if err != nil {
		return nil, err
	}
	graph, err := ParseGraph(version.Graph)
	if err != nil {
		return nil, err
	}
	resume := RunOptions{Completed: map[string]bool{}}
	failedNode := ""
	for _, run := range exec.NodeRuns {
		if run.Status == NodeCompleted {
			resume.Completed[run.NodeID] = true
		}
		if run.Status == NodeFailed {
			failedNode = run.NodeID
		}
	}
	if failedNode == "" && len(exec.NodeRuns) > 0 {
		return nil, apperrors.Conflict(fmt.Errorf("could not locate the failed node for this execution"))
	}
	if err := s.repo.DeleteUnfinishedNodeExecutions(ctx, exec.ID); err != nil {
		return nil, err
	}
	resume.StartAt = failedNode
	s.metrics.NodeRetries.Add(1)
	_ = s.runExecutionFrom(ctx, exec, graph, s.deps, exec.Mode, resume)
	return s.repo.GetExecution(ctx, businessID, executionID)
}

func (s *Service) Cancel(ctx context.Context, businessID, executionID uuid.UUID) (*Execution, error) {
	exec, err := s.repo.GetExecution(ctx, businessID, executionID)
	if err != nil {
		return nil, err
	}
	switch exec.Status {
	case ExecutionCompleted, ExecutionFailed, ExecutionCancelled:
		return nil, apperrors.Conflict(fmt.Errorf("execution has already finished"))
	}
	if err := s.repo.UpdateExecutionStatus(ctx, executionID, ExecutionCancelled, ""); err != nil {
		return nil, err
	}
	return s.repo.GetExecution(ctx, businessID, executionID)
}

func (s *Service) ListExecutions(ctx context.Context, businessID, workflowID uuid.UUID, status string, limit, offset int) ([]Execution, int64, error) {
	return s.repo.ListExecutions(ctx, businessID, workflowID, status, limit, offset)
}

func (s *Service) GetExecution(ctx context.Context, businessID, executionID uuid.UUID) (*Execution, error) {
	return s.repo.GetExecution(ctx, businessID, executionID)
}

func (s *Service) runExecution(ctx context.Context, exec *Execution, graph Graph, deps Deps, mode string) error {
	return s.runExecutionFrom(ctx, exec, graph, deps, mode, RunOptions{})
}

// runExecutionFrom runs one workflow execution and returns an error only when
// the execution record itself could not be updated. A node failure is business
// state (the execution is marked failed and the error is recorded), not an
// event-processing failure.
func (s *Service) runExecutionFrom(ctx context.Context, exec *Execution, graph Graph, deps Deps, mode string, opts RunOptions) error {
	start := time.Now()

	correlation := observability.CorrelationFrom(ctx)
	if correlation.TraceID == "" {
		correlation.TraceID = exec.CorrelationID
	}
	if correlation.CorrelationID == "" {
		correlation.CorrelationID = exec.CorrelationID
	}
	correlation.BusinessID = exec.BusinessID.String()
	correlation.WorkflowID = exec.WorkflowID.String()
	correlation.ExecutionID = exec.ID.String()
	if exec.EventID != nil {
		correlation.EventID = exec.EventID.String()
	}
	ctx = observability.WithLogger(ctx, s.logger)
	ctx = observability.WithCorrelation(ctx, correlation)

	execLogger := observability.FromContext(ctx).With(
		"workflow_version", exec.WorkflowVersion,
		"mode", mode,
		"trigger_type", exec.TriggerType,
	)
	if err := s.repo.UpdateExecutionStatus(ctx, exec.ID, ExecutionRunning, ""); err != nil {
		execLogger.Error("persist execution running status failed", "error", err)
		return fmt.Errorf("mark execution %s running: %w", exec.ID, err)
	}

	execCtx := map[string]any{}
	_ = json.Unmarshal(exec.Context, &execCtx)
	execCtx["business_id"] = exec.BusinessID.String()
	execCtx["workflow_id"] = exec.WorkflowID.String()
	execCtx["execution_id"] = exec.ID.String()
	execCtx["event_type"] = exec.TriggerType
	s.enrichContext(ctx, exec.BusinessID, execCtx)
	rehydrateContext(execCtx)

	if opts.StepOffset == 0 {
		opts.StepOffset = len(opts.Completed)
	}
	opts.Logger = execLogger

	execLogger.Log(ctx, observability.ExecutionLevel(), "workflow execution started",
		"steps_planned", len(graph.Nodes),
		"execution_plan", executionPlan(graph),
		"resumed_from", opts.StartAt,
		"completed_steps", len(opts.Completed),
	)

	results, runErr := RunGraphFrom(ctx, graph, execCtx, deps, opts)
	completed, failed := 0, 0
	for _, res := range results {
		in, _ := json.Marshal(res.Input)
		out, _ := json.Marshal(res.Output)
		started, finished := res.StartedAt, res.FinishedAt
		node := &NodeExecution{
			ExecutionID: exec.ID, BusinessID: exec.BusinessID,
			NodeID: res.NodeID, NodeType: res.NodeType, Status: res.Status,
			Branch: res.Branch, Input: models.JSONB(in), Output: models.JSONB(out),
			Error: res.Error, Attempt: 1, StartedAt: &started, FinishedAt: &finished,
		}
		if err := s.repo.CreateNodeExecution(ctx, node); err != nil {
			execLogger.Error("persist node execution failed",
				"step_id", res.NodeID,
				"action_type", res.NodeType,
				"error", err,
			)
		}
		switch res.Status {
		case NodeCompleted:
			completed++
		case NodeFailed:
			failed++
			s.metrics.RecordNodeFailure(res.NodeType)
		}
	}

	status := ExecutionCompleted
	errMsg := ""
	if runErr != nil {
		status = ExecutionFailed
		errMsg = runErr.Error()
	}
	if raw, err := json.Marshal(execCtx); err == nil {
		if err := s.repo.UpdateExecutionContext(ctx, exec.ID, models.JSONB(raw)); err != nil {
			execLogger.Error("persist execution context failed", "error", err)
		}
	}
	if err := s.repo.UpdateExecutionStatus(ctx, exec.ID, status, errMsg); err != nil {
		execLogger.Error("persist execution status failed", "status", status, "error", err)
		return fmt.Errorf("persist execution %s status %s: %w", exec.ID, status, err)
	}
	s.metrics.RecordExecution(time.Since(start), runErr != nil)
	_ = s.repo.IncrementWorkflowRun(ctx, exec.WorkflowID, time.Now().UTC())
	if status == ExecutionCompleted && mode != "test" && s.usageHook != nil {
		if err := s.usageHook(ctx, exec.BusinessID, exec.ID, time.Now().UTC()); err != nil {
			execLogger.Warn("workflow usage billing failed", "error", err)
		}
	}

	execLogger.Info("workflow execution finished",
		"status", status,
		"steps_completed", completed,
		"steps_failed", failed,
		"steps_executed", len(results),
		"duration_ms", time.Since(start).Milliseconds(),
		"error", errMsg,
	)
	return nil
}

// classifiedOrUnavailable keeps an error the dependency already classified
// (a provider rejection or an empty wallet is a caller problem, not an outage)
// and only falls back to 503 for genuinely unclassified failures.
func classifiedOrUnavailable(err error) error {
	if _, ok := apperrors.HTTPStatus(err); ok {
		return err
	}
	return apperrors.Unavailable(err)
}

// RequestQuotes asks the configured delivery providers for quotes. Booking is
// deliberately a separate operation and is never implied by a quote.
func (s *Service) RequestQuotes(ctx context.Context, businessID uuid.UUID, zone string, totalMinor int64) ([]Quote, error) {
	quotes, err := s.deps.RequestQuote(ctx, businessID, zone, totalMinor)
	if err != nil {
		s.metrics.ProviderFailures.Add(1)
		return nil, classifiedOrUnavailable(err)
	}
	return quotes, nil
}

func (s *Service) BookDelivery(ctx context.Context, businessID uuid.UUID, quoteID string) (map[string]any, error) {
	booking, err := s.deps.BookDelivery(ctx, businessID, quoteID)
	if err != nil {
		s.metrics.ProviderFailures.Add(1)
		return nil, classifiedOrUnavailable(err)
	}
	return booking, nil
}

// ─── Events ──────────────────────────────────────────────────────────────────

// EmitMessageReceived records a customer WhatsApp message as a business event.
// The provider message id makes the event idempotent, so a webhook retry cannot
// answer the same message twice.
func (s *Service) EmitMessageReceived(ctx context.Context, businessID uuid.UUID, message map[string]any) {
	key := stringValue(message["provider_message_id"])
	if key == "" {
		key = uuid.NewString()
	}
	if err := s.EmitEvent(ctx, businessID, "message.received", map[string]any{"message": message}, businessID.String()+":message:"+key); err != nil {
		observability.FromContext(ctx).Error("emit inbound message event failed",
			"business_id", businessID,
			"error", err,
		)
	}
}

// EmitEvent writes a business event to the outbox. The dedupe key makes
// repeated emits of the same business fact idempotent. The trace and request
// identifiers are persisted with the event so asynchronous processing can
// continue the same correlation after the HTTP request has finished.
func (s *Service) EmitEvent(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any, dedupeKey string) error {
	ctx = observability.EnsureTrace(ctx)
	ctx = observability.WithLogger(ctx, s.logger)
	correlation := observability.CorrelationFrom(ctx)
	log := observability.FromContext(ctx).With(
		"event_type", eventType,
		"business_id", businessID,
		"source", eventSource(eventType),
	)

	raw, err := json.Marshal(data)
	if err != nil {
		log.Error("encode event payload failed", "error", err)
		return fmt.Errorf("encode event data: %w", err)
	}
	if dedupeKey == "" {
		dedupeKey = fmt.Sprintf("%s:%s:%s", businessID, eventType, uuid.NewString())
	}
	now := time.Now().UTC()
	entityID := eventEntityID(data)
	event := &Event{
		BusinessID: businessID, EventType: eventType,
		Payload: models.JSONB(raw), DedupeKey: dedupeKey,
		Status: "pending", AvailableAt: now,
		TraceID: correlation.TraceID, RequestID: correlation.RequestID,
	}

	attrs := []any{
		"dedupe_key", dedupeKey,
		"event_created_at", now.Format(time.RFC3339Nano),
	}
	if entityID != "" {
		attrs = append(attrs, "entity_id", entityID)
	}
	if payload := observability.PayloadForLog(data); payload != nil {
		attrs = append(attrs, "payload", payload)
	}
	log.Info("event received", attrs...)

	s.metrics.EventsReceived.Add(1)
	persistStarted := time.Now()
	created, err := s.repo.InsertEvent(ctx, event)
	if err != nil {
		log.Error("event persistence failed",
			"persistence", "automation_events",
			"dedupe_key", dedupeKey,
			"error", err,
		)
		return err
	}
	if !created {
		duplicateAttrs := []any{
			"duplicate", true,
			"dedupe_key", dedupeKey,
			"persistence", "automation_events",
			"duration_ms", time.Since(persistStarted).Milliseconds(),
		}
		if existing, lookupErr := s.repo.EventByDedupeKey(ctx, dedupeKey); lookupErr != nil {
			duplicateAttrs = append(duplicateAttrs, "lookup_error", lookupErr)
		} else if existing != nil {
			duplicateAttrs = append(duplicateAttrs,
				"event_id", existing.ID,
				"status", existing.Status,
				"attempts", existing.Attempts,
			)
		}
		log.Warn("event duplicate ignored", duplicateAttrs...)
		s.metrics.EventsDuplicate.Add(1)
		return nil
	}

	log.Info("event persisted",
		"event_id", event.ID,
		"status", event.Status,
		"persistence", "automation_events",
		"duration_ms", time.Since(persistStarted).Milliseconds(),
	)
	return nil
}

// eventEntityID extracts the business entity an event is about, without
// logging the whole payload.
func eventEntityID(data map[string]any) string {
	if order, ok := data["order"].(map[string]any); ok {
		return stringValue(order["id"])
	}
	if message, ok := data["message"].(map[string]any); ok {
		return stringValue(message["provider_message_id"])
	}
	return ""
}

// ProcessPendingEvents claims one batch, processes it with bounded workers and
// waits for every worker before reporting the batch. A single event failure is
// retried by the outbox; it never makes the batch look successful.
func (s *Service) ProcessPendingEvents(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 20
	}
	started := time.Now()
	ctx = observability.WithLogger(ctx, s.logger)
	log := observability.FromContext(ctx)

	claimStarted := time.Now()
	events, err := s.repo.ClaimPendingEvents(ctx, limit)
	if err != nil {
		log.Error("event claim failed", "events_requested", limit, "error", err)
		return 0, err
	}
	if len(events) == 0 {
		log.Debug("no pending automation events",
			"events_requested", limit,
			"duration_ms", time.Since(started).Milliseconds(),
		)
		return 0, nil
	}

	batchID := observability.NewID()
	workers := s.workerCount
	if workers < 1 {
		workers = 1
	}
	if workers > len(events) {
		workers = len(events)
	}
	eventIDs := make([]string, 0, len(events))
	for i := range events {
		eventIDs = append(eventIDs, events[i].ID.String())
	}
	log.Info("batch started",
		"batch_id", batchID,
		"events_requested", limit,
		"events_claimed", len(events),
		"worker_count", workers,
		"event_ids", eventIDs,
		"claim_duration_ms", time.Since(claimStarted).Milliseconds(),
	)

	summary := s.runBatch(ctx, events, batchID, workers, s.processClaimedEvent)
	summary.Duration = time.Since(started)
	attrs := []any{
		"batch_id", batchID,
		"events_claimed", len(events),
		"processed", summary.Processed,
		"failed", summary.Failed,
		"no_match", summary.NoMatch,
		"duplicate", summary.Duplicate,
		"total_duration_ms", summary.Duration.Milliseconds(),
	}
	if summary.Failed > 0 {
		log.Warn("batch completed with failures", attrs...)
	} else {
		log.Info("batch completed", attrs...)
	}
	return summary.Processed, nil
}

// runBatch is the bounded worker pool. Each worker takes an index, copies its
// event, and writes one result; counters are assembled only after every worker
// has finished, so there are no shared mutable counters.
func (s *Service) runBatch(
	ctx context.Context,
	events []Event,
	batchID string,
	workers int,
	process func(context.Context, *Event, string, int) (eventStatus, error),
) batchSummary {
	if workers < 1 {
		workers = 1
	}
	if workers > len(events) {
		workers = len(events)
	}
	jobs := make(chan int, len(events))
	for index := range events {
		jobs <- index
	}
	close(jobs)

	type item struct {
		status eventStatus
		err    error
	}
	results := make(chan item, len(events))
	var wg sync.WaitGroup
	for worker := 1; worker <= workers; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for index := range jobs {
				event := events[index]
				// Every worker gets its own logger/correlation context, so
				// concurrent events can never borrow another event's ids.
				traceID := event.TraceID
				if traceID == "" {
					traceID = observability.CorrelationFrom(ctx).TraceID
				}
				if traceID == "" {
					// Events written outside the HTTP path still need a stable
					// trace; the event id is unique and already persisted.
					traceID = event.ID.String()
				}
				eventCtx := observability.WithLogger(ctx, s.logger)
				eventCtx = observability.WithCorrelation(eventCtx, observability.Correlation{
					TraceID:    traceID,
					RequestID:  event.RequestID,
					BatchID:    batchID,
					WorkerID:   fmt.Sprintf("worker-%d", workerID),
					EventID:    event.ID.String(),
					BusinessID: event.BusinessID.String(),
				})
				status, err := process(eventCtx, &event, batchID, workerID)
				results <- item{status: status, err: err}
			}
		}(worker)
	}
	wg.Wait()
	close(results)

	var summary batchSummary
	for result := range results {
		switch {
		case result.err != nil:
			summary.Failed++
		case result.status == eventStatusNoMatch:
			summary.NoMatch++
			summary.Processed++
		case result.status == eventStatusDuplicate:
			summary.Duplicate++
			summary.Processed++
		default:
			summary.Processed++
		}
	}
	return summary
}

// processClaimedEvent owns one event: correlation, status persistence and the
// retry decision. The event status is only written as processed when the
// database update succeeds.
func (s *Service) processClaimedEvent(ctx context.Context, event *Event, batchID string, worker int) (eventStatus, error) {
	log := observability.FromContext(ctx)
	attempt := event.Attempts + 1
	log.Info("event processing started",
		"attempt", attempt,
		"created_at", event.CreatedAt.UTC().Format(time.RFC3339Nano),
	)

	outcome, err := s.processEvent(ctx, event)
	if err != nil {
		s.metrics.EventsFailed.Add(1)
		markErr := s.repo.MarkEventFailed(ctx, event.ID, attempt, err.Error())
		backoff := time.Duration(1<<min(attempt, 6)) * time.Second
		attrs := []any{
			"attempt", attempt,
			"error", err,
			"retry_scheduled", markErr == nil,
			"retry_in_seconds", int(backoff.Seconds()),
		}
		if markErr != nil {
			attrs = append(attrs, "retry_error", markErr)
		}
		log.Error("event processing failed", attrs...)
		return eventStatusFailed, err
	}

	if markErr := s.repo.MarkEventProcessed(ctx, event.ID); markErr != nil {
		s.metrics.EventsFailed.Add(1)
		log.Error("persist event processed status failed",
			"final_status", outcome.Status,
			"error", markErr,
		)
		// Requeue rather than leaving the row stuck in processing.
		if retryErr := s.repo.MarkEventFailed(ctx, event.ID, attempt, "status update failed: "+markErr.Error()); retryErr != nil {
			log.Error("requeue event after status failure failed", "error", retryErr)
		}
		return eventStatusFailed, markErr
	}

	s.metrics.EventsProcessed.Add(1)
	switch outcome.Status {
	case eventStatusNoMatch:
		s.metrics.EventsNoMatch.Add(1)
	case eventStatusDuplicate:
		s.metrics.EventsDuplicate.Add(1)
	}
	log.Info("event status persisted",
		"final_status", outcome.Status,
		"workflows_found", outcome.WorkflowsFound,
		"workflows_matched", outcome.WorkflowsMatched,
		"workflows_executed", outcome.WorkflowsExecuted,
		"successful_workflows", outcome.Succeeded,
		"failed_workflows", outcome.Failed,
		"total_duration_ms", outcome.Duration.Milliseconds(),
	)
	return outcome.Status, nil
}

func (s *Service) processEvent(ctx context.Context, event *Event) (eventOutcome, error) {
	started := time.Now()
	log := observability.FromContext(ctx)
	outcome := eventOutcome{
		EventID: event.ID, EventType: event.EventType, BusinessID: event.BusinessID,
	}

	workflows, err := s.repo.ActiveWorkflowsForEvent(ctx, event.BusinessID)
	if err != nil {
		log.Error("retrieve matching workflows failed", "error", err)
		outcome.Duration = time.Since(started)
		outcome.Status = eventStatusFailed
		outcome.Err = err
		return outcome, err
	}
	outcome.WorkflowsFound = len(workflows)
	workflowIDs := make([]string, 0, len(workflows))
	workflowNames := make([]string, 0, len(workflows))
	workflowStatuses := make([]string, 0, len(workflows))
	for i := range workflows {
		workflowIDs = append(workflowIDs, workflows[i].ID.String())
		workflowNames = append(workflowNames, workflows[i].Name)
		workflowStatuses = append(workflowStatuses, string(workflows[i].Status))
	}
	log.Info("matching workflows retrieved",
		"query", "status=active AND published_version > 0",
		"workflows_found", len(workflows),
		"workflow_ids", workflowIDs,
		"workflow_names", workflowNames,
		"workflow_statuses", workflowStatuses,
	)

	var payload map[string]any
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Warn("event payload could not be decoded", "error", err)
	}
	order, _ := payload["order"].(map[string]any)
	message, _ := payload["message"].(map[string]any)
	if order == nil && message == nil {
		order = payload
	}
	execCtx := map[string]any{
		"business_id": event.BusinessID.String(),
		"event_type":  event.EventType,
		"event_id":    event.ID.String(),
	}
	if order != nil {
		execCtx["order"] = order
	}
	if message != nil {
		execCtx["message"] = message
		execCtx["message_text"] = stringValue(message["text"])
		if from := stringValue(message["from"]); from != "" {
			execCtx["customer_phone"] = from
		}
	}
	raw, _ := json.Marshal(execCtx)
	traceID := event.TraceID
	if traceID == "" {
		traceID = event.ID.String()
	}

	var executionErrors []error
	for _, w := range workflows {
		graph, err := ParseGraph(w.PublishedGraph)
		if err != nil {
			executionErrors = append(executionErrors, err)
			log.Error("workflow graph could not be parsed",
				"workflow_id", w.ID,
				"workflow_name", w.Name,
				"workflow_version", w.PublishedVersion,
				"decision", "FAILED",
				"reason", "published graph is invalid",
				"error", err,
			)
			continue
		}
		if !GraphHasTrigger(graph, event.EventType) {
			level := slog.LevelDebug
			if observability.IsDevelopment() {
				level = slog.LevelInfo
			}
			log.Log(ctx, level, "workflow skipped",
				"workflow_id", w.ID,
				"workflow_name", w.Name,
				"trigger_types", workflowTriggerTypes(graph),
				"event_type", event.EventType,
				"trigger_match", false,
				"decision", "SKIPPED",
				"reason", "workflow does not listen for this event",
			)
			continue
		}
		outcome.WorkflowsMatched++
		log.Info("workflow matched",
			"workflow_id", w.ID,
			"workflow_name", w.Name,
			"workflow_version", w.PublishedVersion,
			"trigger_types", workflowTriggerTypes(graph),
			"trigger_match", true,
			"nodes_in_workflow", len(graph.Nodes),
			"decision", "MATCHED",
		)
		exec := &Execution{
			BusinessID: event.BusinessID, WorkflowID: w.ID,
			WorkflowVersion: w.PublishedVersion, EventID: &event.ID,
			TriggerType: event.EventType, Status: ExecutionQueued, Mode: "live",
			Context: models.JSONB(raw), CorrelationID: traceID,
		}
		created, err := s.repo.CreateExecutionIfAbsent(ctx, exec)
		if err != nil {
			log.Error("create execution record failed",
				"workflow_id", w.ID,
				"workflow_name", w.Name,
				"error", err,
			)
			outcome.Duration = time.Since(started)
			outcome.Status = eventStatusFailed
			outcome.Err = err
			logEventCompleted(log, &outcome)
			return outcome, err
		}
		if !created {
			outcome.Duplicates++
			log.Info("workflow execution skipped",
				"workflow_id", w.ID,
				"workflow_name", w.Name,
				"decision", "SKIPPED_DUPLICATE",
				"reason", "an execution for this event and workflow already exists",
			)
			continue
		}
		outcome.WorkflowsExecuted++
		log.Info("workflow execution created",
			"workflow_id", w.ID,
			"workflow_name", w.Name,
			"execution_id", exec.ID,
			"workflow_version", w.PublishedVersion,
		)
		if err := s.runExecution(ctx, exec, graph, s.deps, "live"); err != nil {
			outcome.Failed++
			executionErrors = append(executionErrors, err)
			log.Error("workflow execution could not persist its result",
				"workflow_id", w.ID,
				"execution_id", exec.ID,
				"error", err,
			)
			continue
		}
		outcome.Succeeded++
	}

	outcome.Duration = time.Since(started)
	switch {
	case outcome.WorkflowsMatched == 0:
		outcome.Status = eventStatusNoMatch
	case outcome.Failed > 0 || len(executionErrors) > 0:
		outcome.Status = eventStatusProcessedFailure
	case outcome.WorkflowsExecuted == 0 && outcome.Duplicates > 0:
		outcome.Status = eventStatusDuplicate
	default:
		outcome.Status = eventStatusProcessed
	}
	logEventCompleted(log, &outcome)

	// Workflow failures are recorded on their executions and are not retried as
	// an event (the execution lock would suppress a re-run). Returning no error
	// keeps the event's existing processed semantics; only infrastructure
	// failures above bubble up for a retry.
	return outcome, nil
}

func logEventCompleted(log *slog.Logger, outcome *eventOutcome) {
	message := "event processing completed"
	level := slog.LevelInfo
	switch outcome.Status {
	case eventStatusNoMatch:
		message = "event processing completed with no matching workflow"
	case eventStatusDuplicate:
		message = "event processing completed without new executions"
	case eventStatusProcessedFailure:
		message = "event processing completed with workflow failures"
		level = slog.LevelWarn
	case eventStatusFailed:
		message = "event processing failed"
		level = slog.LevelError
	}
	attrs := []any{
		"final_status", outcome.Status,
		"workflows_found", outcome.WorkflowsFound,
		"workflows_matched", outcome.WorkflowsMatched,
		"workflows_executed", outcome.WorkflowsExecuted,
		"successful_workflows", outcome.Succeeded,
		"failed_workflows", outcome.Failed,
		"duplicate_workflows", outcome.Duplicates,
		"total_duration_ms", outcome.Duration.Milliseconds(),
	}
	if outcome.Err != nil {
		attrs = append(attrs, "error", outcome.Err)
	}
	log.Log(context.Background(), level, message, attrs...)
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// enrichContext fills customer contact details, tags and the merchant's phone
// from the business's own records. Only rows for this business are read.
// enrichContext fills customer contact details, tags and the merchant's phone
// from the business's own records. Order events resolve the customer by id;
// inbound message events resolve the customer by the sender's phone.
func (s *Service) enrichContext(ctx context.Context, businessID uuid.UUID, execCtx map[string]any) {
	order, _ := execCtx["order"].(map[string]any)
	message, _ := execCtx["message"].(map[string]any)
	if order == nil && message == nil {
		return
	}
	var customerID, phone string
	if order != nil {
		customerID, _ = order["customer_id"].(string)
		phone, _ = order["customer_phone"].(string)
	}
	if message != nil {
		if v, ok := message["customer_id"].(string); ok && v != "" {
			customerID = v
		}
		if v, ok := message["from"].(string); ok && v != "" {
			phone = v
		}
	}
	if customerID != "" || phone != "" {
		var row struct {
			FirstName string
			LastName  string
			Phone     string
			Email     string
			TagsText  string
		}
		query := `
			SELECT first_name, last_name,
			       COALESCE(phone, '') AS phone,
			       COALESCE(email, '') AS email,
			       COALESCE(tags::text, '[]') AS tags_text
			FROM customers WHERE id = ? AND business_id = ? LIMIT 1`
		arg := customerID
		if customerID == "" {
			query = `
			SELECT first_name, last_name,
			       COALESCE(phone, '') AS phone,
			       COALESCE(email, '') AS email,
			       COALESCE(tags::text, '[]') AS tags_text
			FROM customers WHERE phone = ? AND business_id = ? LIMIT 1`
			arg = phone
		}
		if err := s.repo.DB().WithContext(ctx).Raw(query, arg, businessID).Scan(&row).Error; err != nil {
			s.logger.Warn("workflow customer enrichment failed", "business_id", businessID, "customer_id", customerID, "error", err)
		} else {
			name := strings.TrimSpace(row.FirstName + " " + row.LastName)
			contacts := map[string]any{"customer_name": name, "customer_phone": row.Phone, "customer_email": row.Email}
			for key, value := range contacts {
				text, _ := value.(string)
				if text == "" {
					continue
				}
				if order != nil {
					order[key] = text
				}
				execCtx[key] = text
			}
			var tags []string
			_ = json.Unmarshal([]byte(row.TagsText), &tags)
			if len(tags) > 0 {
				if order != nil {
					order["customer_tags"] = tags
				}
				execCtx["customer_tags"] = tags
			}
		}
	}

	var owner struct {
		Phone string `gorm:"column:phone"`
	}
	if err := s.repo.DB().WithContext(ctx).Raw(`
		SELECT COALESCE(u.phone, '') AS phone FROM business_members m
		JOIN users u ON u.id = m.user_id
		WHERE m.business_id = ? AND m.role IN ('owner','admin')
		  AND m.status = 'active' AND COALESCE(u.phone, '') <> ''
		ORDER BY CASE m.role WHEN 'owner' THEN 0 ELSE 1 END
		LIMIT 1`, businessID).Scan(&owner).Error; err == nil && owner.Phone != "" {
		execCtx["merchant_phone"] = owner.Phone
	}
}

// rehydrateContext restores typed values that JSON unmarshalling turns into
// generic maps, so a resumed delivery_book can still find its quotes.
func rehydrateContext(execCtx map[string]any) {
	raw, ok := execCtx["quotes"]
	if !ok {
		return
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return
	}
	var quotes []Quote
	if err := json.Unmarshal(encoded, &quotes); err == nil {
		execCtx["quotes"] = quotes
	}
}

func decodeWorkflow(w *Workflow) {
	if g, err := ParseGraph(w.DraftGraph); err == nil {
		w.Graph = g
	}
	if g, err := ParseGraph(w.PublishedGraph); err == nil {
		w.Published = g
	}
}

func sampleOrder() map[string]any {
	return map[string]any{
		"id":             uuid.NewString(),
		"order_number":   "ORD-TEST-0001",
		"customer_id":    uuid.NewString(),
		"customer_name":  "Ada Obi",
		"customer_phone": "+2348012345678",
		"customer_email": "ada@example.com",
		"total_minor":    5000000,
		"discount":       500000,
		"currency":       "NGN",
		"payment_status": "paid",
		"order_status":   "processing",
		"zone":           "Lekki",
		"merchant_phone": "+2348099999999",
		"customer_tags":  []string{"vip"},
	}
}

func defaultString(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
