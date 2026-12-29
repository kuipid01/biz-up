package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	userRepo "github.com/kuipid01/bizup/internal/modules/users/repository"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

type Service struct {
	repo     *Repository
	userRepo *userRepo.Repository
	deps     Deps
	safeDeps Deps
	logger   *slog.Logger
	metrics  *Metrics

	setupRefreshing sync.Map
	usageHook       func(ctx context.Context, businessID, executionID uuid.UUID, occurredAt time.Time) error
	workerCount     int

	// publicBaseURL is the origin carriers reach this server on; delivery
	// webhook URLs are derived from it.
	publicBaseURL string

	// eventObservers see every processed outbox event once. Email Studio and
	// the AI conversation assistant subscribe here so they share the workflow
	// outbox instead of adding competing DB pollers.
	eventObservers     []func(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any)
	durableJobProvider func(eventType string, payload map[string]any) []BackgroundJobSpec
	jobHandlers        map[string]BackgroundJobHandler
	jobWorkers         map[string]int

	// deadJobHook receives every background job that exhausts its attempts.
	// Wiring uses it to emit an alert; tests use it to observe dead jobs.
	deadJobHook func(BackgroundJob, error)
}

type BackgroundJobHandler func(context.Context, BackgroundJob) error

func (s *Service) SetDurableJobProvider(provider func(eventType string, payload map[string]any) []BackgroundJobSpec) {
	s.durableJobProvider = provider
}

func (s *Service) SetBackgroundJobHandler(kind string, handler BackgroundJobHandler) {
	if s.jobHandlers == nil {
		s.jobHandlers = make(map[string]BackgroundJobHandler)
	}
	s.jobHandlers[kind] = handler
}

// SetEventObserver replaces registered side consumers with a single observer.
// Observers must not block: they run inside the dispatcher loop.
func (s *Service) SetEventObserver(observer func(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any)) {
	if observer == nil {
		s.eventObservers = nil
		return
	}
	s.eventObservers = []func(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any){observer}
}

// AddEventObserver appends a non-blocking side consumer that observes
// processed outbox events alongside existing observers.
func (s *Service) AddEventObserver(observer func(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any)) {
	if observer == nil {
		return
	}
	s.eventObservers = append(s.eventObservers, observer)
}

// SetExecutionUsageHook lets billing charge one successful execution per
// execution ID without coupling the workflow engine to the billing module.
func (s *Service) SetExecutionUsageHook(hook func(ctx context.Context, businessID, executionID uuid.UUID, occurredAt time.Time) error) {
	s.usageHook = hook
}

func NewService(repo *Repository, userRepo *userRepo.Repository, deps Deps, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	safe := SafeDeps{}
	if dbd, ok := deps.(*DBDeps); ok {
		safe.FindRiderFn = dbd.FindRider
	}
	return &Service{repo: repo, userRepo: userRepo, deps: deps, safeDeps: safe, logger: logger, metrics: NewMetrics(), workerCount: 4, jobHandlers: make(map[string]BackgroundJobHandler)}
}

// SetWorkerCount bounds how many claimed events one batch processes at once.
// Values outside 1..32 keep the default so a typo cannot exhaust the DB pool.
func (s *Service) SetWorkerCount(count int) {
	if count >= 1 && count <= 32 {
		s.workerCount = count
	}
}

func (s *Service) Metrics() *Metrics { return s.metrics }

const defaultBackgroundJobWorkers = 4

// SetBackgroundJobWorkers sets how many concurrent workers run one job kind.
// Each kind gets its own pool, so slow AI replies cannot block paid-order
// confirmation, summaries or email sends. Values outside 1..64 are ignored.
func (s *Service) SetBackgroundJobWorkers(kind string, workers int) {
	if strings.TrimSpace(kind) == "" || workers < 1 || workers > 64 {
		return
	}
	if s.jobWorkers == nil {
		s.jobWorkers = map[string]int{}
	}
	s.jobWorkers[kind] = workers
}

// SetDeadJobHook installs a callback that fires once when a job becomes dead
// (all attempts failed). It is used for alerting and in tests.
func (s *Service) SetDeadJobHook(hook func(BackgroundJob, error)) {
	s.deadJobHook = hook
}

func (s *Service) backgroundWorkersFor(kind string) int {
	if s.jobWorkers != nil {
		if n := s.jobWorkers[kind]; n > 0 {
			return n
		}
	}
	return defaultBackgroundJobWorkers
}

// StartBackgroundWorkers claims durable jobs with PostgreSQL leases. Every job
// kind gets its own concurrent worker pool: handlers execute after the claim
// transaction commits, so crashes and deployments leave unfinished work
// recoverable, and one slow kind cannot starve the others.
func (s *Service) StartBackgroundWorkers(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	kinds := make([]string, 0, len(s.jobHandlers))
	for kind := range s.jobHandlers {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		kind := kind
		workers := s.backgroundWorkersFor(kind)
		for i := 0; i < workers; i++ {
			workerID := observability.NewID() + ":" + kind + ":" + strconv.Itoa(i)
			go s.runBackgroundWorker(ctx, workerID, kind, interval)
		}
	}
}

// runBackgroundWorker polls one job kind until it finds due work, then drains
// available jobs one at a time. Several goroutines of the same kind run in
// parallel; SKIP LOCKED keeps them on different jobs.
func (s *Service) runBackgroundWorker(ctx context.Context, workerID, kind string, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	log := s.logger.With("service", "workflows")
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for {
			jobs, err := s.repo.ClaimBackgroundJobsOfKind(ctx, workerID, kind, 10, 10*time.Minute)
			if err != nil {
				log.Error("Background jobs could not be claimed",
					"event", "background_jobs.claim_failed",
					"kind", kind,
					errorGroup("claim_failed", err.Error(), true),
				)
				break
			}
			if len(jobs) == 0 {
				break
			}
			for i := range jobs {
				s.executeBackgroundJob(ctx, log, workerID, jobs[i])
			}
			if ctx.Err() != nil {
				return
			}
		}
	}
}

func (s *Service) executeBackgroundJob(ctx context.Context, log *slog.Logger, workerID string, job BackgroundJob) {
	handler := s.jobHandlers[job.Kind]
	if handler == nil {
		_ = s.repo.FailBackgroundJob(ctx, job.ID, workerID, true,
			"unsupported background job type: "+job.Kind, 0)
		s.recordDeadJob(log, job, fmt.Errorf("unsupported background job type: %s", job.Kind))
		return
	}
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	err := handler(runCtx, job)
	cancel()
	if err == nil {
		if err := s.repo.CompleteBackgroundJob(ctx, job.ID, workerID); err != nil {
			log.Error("Background job completion could not be persisted",
				"event", "background_job.complete_failed",
				"job_id", job.ID,
				errorGroup("persistence_error", err.Error(), true),
			)
			return
		}
		s.metrics.BackgroundCompleted.Add(1)
		return
	}
	s.metrics.BackgroundFailed.Add(1)
	attemptDelay := time.Duration(1<<min(job.Attempts, 5)) * time.Second
	jitter := time.Duration((job.ID.String()[0] & 7)) * 100 * time.Millisecond
	_ = s.repo.FailBackgroundJob(ctx, job.ID, workerID, false, err.Error(), attemptDelay+jitter)
	if job.Attempts >= job.MaxAttempts {
		s.recordDeadJob(log, job, err)
	}
}

// recordDeadJob emits the alert signal and metric for a job that exhausted its
// attempts. The job stays in the database so it can be listed and replayed.
func (s *Service) recordDeadJob(log *slog.Logger, job BackgroundJob, err error) {
	s.metrics.BackgroundDead.Add(1)
	log.Error("Background job exhausted its attempts and is dead",
		"event", "background_job.dead",
		"job_id", job.ID.String(),
		"business_id", job.BusinessID.String(),
		"kind", job.Kind,
		"attempts", job.Attempts,
		errorGroup("job_dead", err.Error(), false),
	)
	if s.deadJobHook != nil {
		s.deadJobHook(job, err)
	}
}

// ListDeadBackgroundJobs lists one business's dead jobs so an operator can
// inspect and replay them.
func (s *Service) ListDeadBackgroundJobs(ctx context.Context, businessID uuid.UUID, limit int) ([]BackgroundJob, error) {
	return s.repo.ListDeadBackgroundJobs(ctx, businessID, limit)
}

// ReplayDeadBackgroundJob puts one dead job back in the pending queue.
func (s *Service) ReplayDeadBackgroundJob(ctx context.Context, businessID, jobID uuid.UUID) (bool, error) {
	return s.repo.ReplayBackgroundJob(ctx, businessID, jobID)
}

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
	if err := s.repo.RequestExecutionCancellation(ctx, businessID, executionID); err != nil {
		return nil, err
	}
	return s.repo.GetExecution(ctx, businessID, executionID)
}

// ResumeWaitingExecution resumes a durable wait continuation at the exact
// published workflow version and node recorded by the background job.
func (s *Service) ResumeWaitingExecution(ctx context.Context, businessID, executionID uuid.UUID, resumeNodeID string) error {
	exec, err := s.repo.GetExecution(ctx, businessID, executionID)
	if err != nil {
		return err
	}
	if exec.CancellationRequestedAt != nil || exec.Status == ExecutionCancelled {
		return nil
	}
	if exec.Status != ExecutionWaiting {
		return nil
	}
	if exec.WaitUntil != nil && exec.WaitUntil.After(time.Now().UTC()) {
		return fmt.Errorf("workflow continuation is not due")
	}
	if strings.TrimSpace(resumeNodeID) == "" {
		return fmt.Errorf("workflow continuation has no resume node")
	}
	version, err := s.repo.GetPublishedVersion(ctx, businessID, exec.WorkflowID, exec.WorkflowVersion)
	if err != nil {
		return err
	}
	graph, err := ParseGraph(version.Graph)
	if err != nil {
		return err
	}
	completed := map[string]bool{}
	for _, run := range exec.NodeRuns {
		if run.Status == NodeCompleted {
			completed[run.NodeID] = true
		}
	}
	opts := RunOptions{
		StartAt:   resumeNodeID,
		Completed: completed,
	}
	return s.runExecutionFrom(ctx, exec, graph, s.deps, "live", opts)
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

	workerID := "exec-" + uuid.NewString()
	fencingToken, leaseErr := s.repo.StartExecutionLease(ctx, exec.ID, workerID, 2*time.Minute)
	if leaseErr != nil {
		return leaseErr
	}
	renewCtx, stopRenew := context.WithCancel(ctx)
	defer stopRenew()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				_ = s.repo.RenewExecutionLease(renewCtx, exec.ID, workerID, fencingToken, 2*time.Minute)
			}
		}
	}()
	// Capture the database context before the caller rebinds ctx below;
	// reading the captured variable from this goroutine would race with it.
	pollCtx := context.WithoutCancel(ctx)
	executionCtx, cancelExecution := context.WithCancel(ctx)
	defer cancelExecution()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				cancelled, err := s.repo.ExecutionCancellationRequested(pollCtx, exec.ID)
				if err == nil && cancelled {
					cancelExecution()
					return
				}
			}
		}
	}()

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
		"service", "workflows",
		workflowGroup(
			exec.WorkflowID.String(),
			exec.WorkflowName,
			"execution_id", exec.ID.String(),
			"version", exec.WorkflowVersion,
			"mode", mode,
			"trigger_type", exec.TriggerType,
		),
	)
	if err := s.repo.UpdateExecutionStatus(ctx, exec.ID, ExecutionRunning, ""); err != nil {
		execLogger.Error("Execution running status could not be persisted",
			"event", "workflow.execution.persist_failed",
			errorGroup("persistence_error", err.Error(), true),
		)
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

	execLogger.Log(ctx, observability.ExecutionLevel(), "Workflow execution started",
		"event", "workflow.execution.started",
		slog.Group("input",
			"steps_planned", len(graph.Nodes),
			slog.Any("plan", executionPlan(graph)),
			"resumed_from", opts.StartAt,
			"completed_steps", len(opts.Completed),
		),
	)

	results, runErr := RunGraphFrom(executionCtx, graph, execCtx, deps, opts)
	if runErr == nil && execCtx["workflow_waiting"] == true {
		waitUntil, _ := time.Parse(time.RFC3339, stringValue(execCtx["workflow_wait_until"]))
		resumeNode, _ := execCtx["workflow_resume_node"].(string)
		waitNode, _ := execCtx["workflow_wait_node"].(string)
		if waitUntil.IsZero() {
			waitUntil = time.Now().UTC().Add(time.Minute)
		}
		if err := s.repo.ScheduleExecutionWaitWithJob(ctx, exec.ID, exec.BusinessID, workerID, fencingToken, waitNode, resumeNode, waitUntil); err != nil {
			return err
		}
		stopRenew()
		return nil
	}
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
			execLogger.Error("Node execution could not be persisted",
				"event", "workflow.node.persist_failed",
				nodeGroup(res.NodeID, res.NodeType),
				errorGroup("persistence_error", err.Error(), true),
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
		cancelled, cancellationErr := s.repo.ExecutionCancellationRequested(ctx, exec.ID)
		if cancellationErr == nil && cancelled {
			status = ExecutionCancelled
			errMsg = ""
		} else {
			status = ExecutionFailed
			errMsg = runErr.Error()
		}
	}
	if raw, err := json.Marshal(execCtx); err == nil {
		if err := s.repo.UpdateExecutionContext(ctx, exec.ID, models.JSONB(raw)); err != nil {
			execLogger.Error("Execution context could not be persisted",
				"event", "workflow.execution.persist_failed",
				errorGroup("persistence_error", err.Error(), true),
			)
		}
	}
	if err := s.repo.UpdateExecutionStatus(ctx, exec.ID, status, errMsg); err != nil {
		execLogger.Error("Execution status could not be persisted",
			"event", "workflow.execution.persist_failed",
			decisionGroup(string(status), ""),
			errorGroup("persistence_error", err.Error(), true),
		)
		return fmt.Errorf("persist execution %s status %s: %w", exec.ID, status, err)
	}
	s.metrics.RecordExecution(time.Since(start), runErr != nil)
	_ = s.repo.IncrementWorkflowRun(ctx, exec.WorkflowID, time.Now().UTC())
	if status == ExecutionCompleted && mode != "test" && s.usageHook != nil {
		if err := s.usageHook(ctx, exec.BusinessID, exec.ID, time.Now().UTC()); err != nil {
			execLogger.Warn("Workflow usage billing failed",
				"event", "workflow.billing.failed",
				errorGroup("billing_failed", err.Error(), false),
			)
		}
	}

	finishedAttrs := []any{
		"event", "workflow.execution.finished",
		slog.Group("result",
			"status", status,
			"steps_completed", completed,
			"steps_failed", failed,
			"steps_executed", len(results),
		),
		timingGroup(time.Since(start)),
	}
	if errMsg != "" {
		finishedAttrs = append(finishedAttrs, errorGroup("workflow_failed", errMsg, false))
	}
	execLogger.Info("Workflow execution finished", finishedAttrs...)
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
	booking, err := s.deps.BookDelivery(ctx, businessID, "", quoteID)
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
		observability.FromContext(ctx).With("service", "workflows").Error("Inbound message event could not be emitted",
			"event", "event.emit.failed",
			slog.Group("trigger", "type", "message.received", "source", "whatsapp", "business_id", businessID.String()),
			errorGroup("emit_failed", err.Error(), false),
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
	if dedupeKey == "" {
		dedupeKey = fmt.Sprintf("%s:%s:%s", businessID, eventType, uuid.NewString())
	}
	log := observability.FromContext(ctx).With(
		"service", "workflows",
		slog.Group("trigger",
			"type", eventType,
			"source", eventSource(eventType),
			"dedupe_key", dedupeKey,
			"business_id", businessID.String(),
		),
	)

	raw, err := json.Marshal(data)
	if err != nil {
		log.Error("Automation event could not be encoded",
			"event", "event.encode.failed",
			errorGroup("encode_failed", err.Error(), false),
		)
		return fmt.Errorf("encode event data: %w", err)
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
		"event", "event.received",
		"event_created_at", now.Format(time.RFC3339Nano),
	}
	if entityID != "" {
		attrs = append(attrs, "entity_id", entityID)
	}
	if payload := observability.PayloadForLog(data); payload != nil {
		attrs = append(attrs, slog.Any("payload", payload))
	}
	log.Info("Automation event received", attrs...)

	s.metrics.EventsReceived.Add(1)
	persistStarted := time.Now()
	created, err := s.repo.InsertEvent(ctx, event)
	if err != nil {
		log.Error("Automation event could not be persisted",
			"event", "event.persist.failed",
			"persistence", "automation_events",
			errorGroup("persistence_error", err.Error(), true),
		)
		return err
	}
	if !created {
		duplicateAttrs := []any{
			"event", "event.duplicate",
			"duplicate", true,
			"persistence", "automation_events",
			timingGroup(time.Since(persistStarted)),
		}
		if existing, lookupErr := s.repo.EventByDedupeKey(ctx, dedupeKey); lookupErr != nil {
			duplicateAttrs = append(duplicateAttrs, errorGroup("lookup_failed", lookupErr.Error(), false))
		} else if existing != nil {
			duplicateAttrs = append(duplicateAttrs,
				"event_id", existing.ID,
				"status", existing.Status,
				"attempts", existing.Attempts,
			)
		}
		log.Warn("Automation event ignored as a duplicate", duplicateAttrs...)
		s.metrics.EventsDuplicate.Add(1)
		return nil
	}

	log.Info("Automation event persisted",
		"event", "event.persisted",
		"event_id", event.ID,
		"status", event.Status,
		"persistence", "automation_events",
		timingGroup(time.Since(persistStarted)),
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
	log := observability.FromContext(ctx).With("service", "workflows")

	claimStarted := time.Now()
	events, err := s.repo.ClaimPendingEvents(ctx, limit)
	if err != nil {
		log.Error("Automation events could not be claimed",
			"event", "batch.claim.failed",
			"events_requested", limit,
			errorGroup("claim_failed", err.Error(), true),
		)
		return 0, err
	}
	if len(events) == 0 {
		// log.Debug("No pending automation events",
		// 	"event", "batch.empty",
		// 	"events_requested", limit,
		// 	timingGroup(time.Since(started)),
		// )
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
	log.Info("Automation batch started",
		"event", "batch.started",
		slog.Group("batch",
			"id", batchID,
			"events_requested", limit,
			"events_claimed", len(events),
			"workers", workers,
			slog.Any("event_ids", eventIDs),
		),
		timingGroup(time.Since(claimStarted)),
	)

	summary := s.runBatch(ctx, events, batchID, workers, s.processClaimedEvent)
	summary.Duration = time.Since(started)
	attrs := []any{
		"event", "batch.completed",
		slog.Group("batch",
			"id", batchID,
			"events_claimed", len(events),
			"processed", summary.Processed,
			"failed", summary.Failed,
			"no_match", summary.NoMatch,
			"duplicate", summary.Duplicate,
		),
		timingGroup(summary.Duration),
	}
	if summary.Failed > 0 {
		attrs = append(attrs, decisionGroup("completed_with_failures", "one or more events failed"))
		log.Warn("Automation batch completed with failures", attrs...)
	} else {
		log.Info("Automation batch completed", attrs...)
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
	log := observability.FromContext(ctx).With("service", "workflows")
	attempt := event.Attempts + 1
	renewCtx, stopRenew := context.WithCancel(ctx)
	defer stopRenew()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				if event.LockedBy != "" {
					_ = s.repo.RenewEventLease(renewCtx, event.ID, event.LockedBy, event.FencingToken, 2*time.Minute)
				}
			}
		}
	}()
	log.Info("Automation event processing started",
		"event", "event.processing.started",
		"attempt", attempt,
		"event_created_at", event.CreatedAt.UTC().Format(time.RFC3339Nano),
	)

	outcome, err := s.processEvent(ctx, event)
	if err != nil {
		s.metrics.EventsFailed.Add(1)
		markErr := s.repo.MarkEventFailedForWorker(ctx, event.ID, event.LockedBy, event.FencingToken, attempt, err.Error())
		backoff := time.Duration(1<<min(attempt, 6)) * time.Second
		retryAttrs := []any{"scheduled", markErr == nil}
		if markErr == nil {
			retryAttrs = append(retryAttrs, "in_seconds", int(backoff.Seconds()))
		} else {
			retryAttrs = append(retryAttrs, "error", observability.RedactText(markErr.Error()))
		}
		attrs := []any{
			"event", "event.processing.failed",
			"attempt", attempt,
			errorGroup("processing_failed", err.Error(), false),
			slog.Group("retry", retryAttrs...),
		}
		log.Error("Automation event processing failed", attrs...)
		return eventStatusFailed, err
	}

	payload := make(map[string]any)
	if len(event.Payload) > 0 {
		_ = json.Unmarshal(event.Payload, &payload)
	}
	payload["workflows_matched"] = outcome.WorkflowsMatched
	var specs []BackgroundJobSpec
	if s.durableJobProvider != nil {
		specs = s.durableJobProvider(event.EventType, payload)
	}
	var markErr error
	if len(specs) > 0 {
		markErr = s.repo.CompleteEventWithJobsForWorker(ctx, event.ID, event.BusinessID, event.LockedBy, event.FencingToken, specs)
	} else {
		markErr = s.repo.MarkEventProcessedForWorker(ctx, event.ID, event.LockedBy, event.FencingToken)
	}
	if markErr != nil {
		s.metrics.EventsFailed.Add(1)
		log.Error("Automation event status could not be persisted",
			"event", "event.status.persist_failed",
			decisionGroup(string(outcome.Status), ""),
			errorGroup("persistence_error", markErr.Error(), true),
		)
		// Requeue rather than leaving the row stuck in processing.
		if retryErr := s.repo.MarkEventFailedForWorker(ctx, event.ID, event.LockedBy, event.FencingToken, attempt, "status update failed: "+markErr.Error()); retryErr != nil {
			log.Error("Automation event could not be requeued",
				"event", "event.requeue.failed",
				errorGroup("persistence_error", retryErr.Error(), true),
			)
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
	log.Info("Automation event status persisted",
		"event", "event.status.persisted",
		decisionGroup(string(outcome.Status), "",
			"workflows_found", outcome.WorkflowsFound,
			"workflows_matched", outcome.WorkflowsMatched,
			"workflows_executed", outcome.WorkflowsExecuted,
			"succeeded", outcome.Succeeded,
			"failed", outcome.Failed,
		),
		timingGroup(outcome.Duration),
	)
	return outcome.Status, nil
}

func (s *Service) processEvent(ctx context.Context, event *Event) (eventOutcome, error) {
	started := time.Now()
	log := observability.FromContext(ctx).With("service", "workflows")
	outcome := eventOutcome{
		EventID: event.ID, EventType: event.EventType, BusinessID: event.BusinessID,
	}
	active, activeErr := s.repo.BusinessActive(ctx, event.BusinessID)
	if activeErr != nil {
		outcome.Duration = time.Since(started)
		outcome.Status = eventStatusFailed
		outcome.Err = activeErr
		return outcome, activeErr
	}
	if !active {
		// Workspaces pending deletion (or otherwise inactive) stop all
		// outbound automations, campaigns and AI-triggered workflow steps.
		outcome.Duration = time.Since(started)
		outcome.Status = eventStatusNoMatch
		return outcome, nil
	}

	workflows, err := s.repo.ActiveWorkflowsForEvent(ctx, event.BusinessID)
	if err != nil {
		log.Error("Matching workflows could not be retrieved",
			"event", "workflow.candidates.failed",
			errorGroup("query_failed", err.Error(), true),
		)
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
	log.Info("Matching workflows retrieved",
		"event", "workflow.candidates.found",
		slog.Group("candidates",
			"query", "status=active AND published_version > 0",
			"count", len(workflows),
			slog.Any("ids", workflowIDs),
			slog.Any("names", workflowNames),
			slog.Any("statuses", workflowStatuses),
		),
	)

	var payload map[string]any
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Warn("Automation event payload could not be decoded",
			"event", "event.payload.invalid",
			errorGroup("decode_failed", err.Error(), false),
		)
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
			log.Error("Workflow graph could not be parsed",
				"event", "workflow.failed",
				workflowGroup(w.ID.String(), w.Name, "version", w.PublishedVersion),
				decisionGroup("FAILED", "published graph is invalid"),
				errorGroup("invalid_graph", err.Error(), false),
			)
			continue
		}
		if !GraphHasTrigger(graph, event.EventType) {
			level := slog.LevelDebug
			if observability.IsDevelopment() {
				level = slog.LevelInfo
			}
			log.Log(ctx, level, "Workflow skipped",
				"event", "workflow.skipped",
				workflowGroup(w.ID.String(), w.Name, "version", w.PublishedVersion),
				triggerGroup(event.EventType, eventSource(event.EventType), false,
					slog.Any("accepted_types", workflowTriggerTypes(graph)),
				),
				decisionGroup("SKIPPED", "workflow does not listen for this event"),
			)
			continue
		}
		outcome.WorkflowsMatched++
		log.Info("Workflow matched",
			"event", "workflow.matched",
			workflowGroup(w.ID.String(), w.Name,
				"version", w.PublishedVersion,
				"nodes", len(graph.Nodes),
			),
			triggerGroup(event.EventType, eventSource(event.EventType), true,
				slog.Any("accepted_types", workflowTriggerTypes(graph)),
			),
			decisionGroup("MATCHED", ""),
		)
		exec := &Execution{
			BusinessID: event.BusinessID, WorkflowID: w.ID,
			WorkflowVersion: w.PublishedVersion, EventID: &event.ID,
			TriggerType: event.EventType, Status: ExecutionQueued, Mode: "live",
			Context: models.JSONB(raw), CorrelationID: traceID,
			// Display-only; GORM ignores it, logs use it to name the workflow.
			WorkflowName: w.Name,
		}
		created, err := s.repo.CreateExecutionIfAbsent(ctx, exec)
		if err != nil {
			log.Error("Workflow execution could not be created",
				"event", "workflow.execution.create_failed",
				workflowGroup(w.ID.String(), w.Name),
				errorGroup("persistence_error", err.Error(), true),
			)
			outcome.Duration = time.Since(started)
			outcome.Status = eventStatusFailed
			outcome.Err = err
			if len(s.eventObservers) > 0 {
				// Pass workflow match stats so downstream sinks (e.g. AI assistant)
				// know whether an explicit automation workflow already handled this event.
				observerCtx := make(map[string]any, len(execCtx)+1)
				for k, v := range execCtx {
					observerCtx[k] = v
				}
				observerCtx["workflows_matched"] = outcome.WorkflowsMatched
				for _, observer := range s.eventObservers {
					observer(ctx, event.BusinessID, event.EventType, observerCtx)
				}
			}
			logEventCompleted(log, &outcome)
			return outcome, err
		}
		if !created {
			outcome.Duplicates++
			log.Info("Workflow execution skipped",
				"event", "workflow.execution.skipped",
				workflowGroup(w.ID.String(), w.Name),
				decisionGroup("SKIPPED_DUPLICATE", "an execution for this event and workflow already exists"),
			)
			continue
		}
		outcome.WorkflowsExecuted++
		log.Info("Workflow execution created",
			"event", "workflow.execution.created",
			workflowGroup(w.ID.String(), w.Name,
				"execution_id", exec.ID.String(),
				"version", w.PublishedVersion,
			),
		)
		if err := s.runExecution(ctx, exec, graph, s.deps, "live"); err != nil {
			outcome.Failed++
			executionErrors = append(executionErrors, err)
			log.Error("Workflow execution result could not be persisted",
				"event", "workflow.execution.failed",
				workflowGroup(w.ID.String(), w.Name, "execution_id", exec.ID.String()),
				errorGroup("persistence_error", err.Error(), true),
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
	if len(s.eventObservers) > 0 {
		// Pass workflow match stats so downstream sinks (e.g. AI assistant)
		// know whether an explicit automation workflow already handled this event.
		observerCtx := make(map[string]any, len(execCtx)+1)
		for k, v := range execCtx {
			observerCtx[k] = v
		}
		observerCtx["workflows_matched"] = outcome.WorkflowsMatched
		for _, observer := range s.eventObservers {
			observer(ctx, event.BusinessID, event.EventType, observerCtx)
		}
	}
	logEventCompleted(log, &outcome)

	// Workflow failures are recorded on their executions and are not retried as
	// an event (the execution lock would suppress a re-run). Returning no error
	// keeps the event's existing processed semantics; only infrastructure
	// failures above bubble up for a retry.
	return outcome, nil
}

func logEventCompleted(log *slog.Logger, outcome *eventOutcome) {
	message := "Automation event processing completed"
	eventName := "event.processing.completed"
	level := slog.LevelInfo
	switch outcome.Status {
	case eventStatusNoMatch:
		message = "Automation event processing completed with no matching workflow"
	case eventStatusDuplicate:
		message = "Automation event processing completed without new executions"
	case eventStatusProcessedFailure:
		message = "Automation event processing completed with workflow failures"
		level = slog.LevelWarn
	case eventStatusFailed:
		message = "Automation event processing failed"
		eventName = "event.processing.failed"
		level = slog.LevelError
	}
	attrs := []any{
		"event", eventName,
		triggerGroup(outcome.EventType, eventSource(outcome.EventType), outcome.WorkflowsMatched > 0),
		decisionGroup(string(outcome.Status), "",
			"workflows_found", outcome.WorkflowsFound,
			"workflows_matched", outcome.WorkflowsMatched,
			"workflows_executed", outcome.WorkflowsExecuted,
			"succeeded", outcome.Succeeded,
			"failed", outcome.Failed,
			"duplicates", outcome.Duplicates,
		),
		timingGroup(outcome.Duration),
	}
	if outcome.Err != nil {
		attrs = append(attrs, errorGroup("processing_failed", outcome.Err.Error(), false))
	}
	log.Log(context.Background(), level, message, attrs...)
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// enrichContext fills customer contact details, tags and the merchant's phone
// from the business's own records. Only rows for this business are read.
// enrichContext fills customer contact details, tags and the merchant's phone
// from the business's own records. Order events resolve the customer by id;
// inbound message events resolve the customer by the sender's phone.

func (s *Service) enrichContext(
	ctx context.Context,
	businessID uuid.UUID,
	execCtx map[string]any,
) {
	order, _ := execCtx["order"].(map[string]any)
	message, _ := execCtx["message"].(map[string]any)

	// --------------------------------------------------
	// 1. Enrich customer information
	// --------------------------------------------------

	if order != nil || message != nil {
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
                FROM customers
                WHERE id = ? AND business_id = ?
                LIMIT 1
            `

			arg := customerID

			if customerID == "" {
				query = `
                    SELECT first_name, last_name,
                           COALESCE(phone, '') AS phone,
                           COALESCE(email, '') AS email,
                           COALESCE(tags::text, '[]') AS tags_text
                    FROM customers
                    WHERE phone = ? AND business_id = ?
                    LIMIT 1
                `
				arg = phone
			}

			if err := s.repo.DB().
				WithContext(ctx).
				Raw(query, arg, businessID).
				Scan(&row).Error; err != nil {

				s.logger.With("service", "workflows").Warn(
					"Workflow customer context enrichment failed",
					"event", "workflow.context.customer_enrichment_failed",
					"business_id", businessID,
					"customer_id", customerID,
					errorGroup("enrichment_failed", err.Error(), false),
				)
			} else {
				name := strings.TrimSpace(
					row.FirstName + " " + row.LastName,
				)

				contacts := map[string]string{
					"customer_name":  name,
					"customer_phone": row.Phone,
					"customer_email": row.Email,
				}

				for key, value := range contacts {
					if value == "" {
						continue
					}

					if order != nil {
						order[key] = value
					}

					execCtx[key] = value
				}

				var tags []string
				if err := json.Unmarshal(
					[]byte(row.TagsText),
					&tags,
				); err == nil && len(tags) > 0 {
					if order != nil {
						order["customer_tags"] = tags
					}

					execCtx["customer_tags"] = tags
				}
			}
		}
	}

	// --------------------------------------------------
	// 2. Enrich merchant information
	// --------------------------------------------------

	if s.userRepo == nil {
		return
	}

	user, err := s.userRepo.GetUserFromBusinessId(ctx, businessID)

	if err != nil {
		s.logger.With("service", "workflows").Warn(
			"Workflow merchant context enrichment failed",
			"event", "workflow.context.merchant_enrichment_failed",
			"business_id", businessID,
			errorGroup("merchant_lookup_failed", err.Error(), false),
		)
		return
	}

	if user != nil {
		if user.Phone != "" {
			execCtx["merchant_phone"] = user.Phone
		}
		if user.Email != "" {
			execCtx["merchant_email"] = user.Email
		}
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
