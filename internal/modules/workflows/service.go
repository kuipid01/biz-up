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
)

type Service struct {
	repo     *Repository
	deps     Deps
	safeDeps Deps
	logger   *slog.Logger
	metrics  *Metrics

	setupRefreshing sync.Map
	usageHook       func(ctx context.Context, businessID, executionID uuid.UUID, occurredAt time.Time) error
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
	return &Service{repo: repo, deps: deps, safeDeps: safe, logger: logger, metrics: NewMetrics()}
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
	s.runExecution(ctx, exec, w.Graph, s.safeDeps, "test")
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
	s.runExecutionFrom(ctx, exec, graph, s.deps, exec.Mode, resume)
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

func (s *Service) runExecution(ctx context.Context, exec *Execution, graph Graph, deps Deps, mode string) {
	s.runExecutionFrom(ctx, exec, graph, deps, mode, RunOptions{})
}

func (s *Service) runExecutionFrom(ctx context.Context, exec *Execution, graph Graph, deps Deps, mode string, opts RunOptions) {
	start := time.Now()
	_ = s.repo.UpdateExecutionStatus(ctx, exec.ID, ExecutionRunning, "")
	execCtx := map[string]any{}
	_ = json.Unmarshal(exec.Context, &execCtx)
	execCtx["business_id"] = exec.BusinessID.String()
	execCtx["workflow_id"] = exec.WorkflowID.String()
	execCtx["execution_id"] = exec.ID.String()
	execCtx["event_type"] = exec.TriggerType
	s.enrichContext(ctx, exec.BusinessID, execCtx)
	rehydrateContext(execCtx)

	results, runErr := RunGraphFrom(ctx, graph, execCtx, deps, opts)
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
			s.logger.Error("persist node execution failed", "execution_id", exec.ID, "node_id", res.NodeID, "error", err)
		}
		if res.Status == NodeFailed {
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
			s.logger.Error("persist execution context failed", "execution_id", exec.ID, "error", err)
		}
	}
	if err := s.repo.UpdateExecutionStatus(ctx, exec.ID, status, errMsg); err != nil {
		s.logger.Error("persist execution status failed", "execution_id", exec.ID, "error", err)
	}
	s.metrics.RecordExecution(time.Since(start), runErr != nil)
	_ = s.repo.IncrementWorkflowRun(ctx, exec.WorkflowID, time.Now().UTC())
	if status == ExecutionCompleted && mode != "test" && s.usageHook != nil {
		if err := s.usageHook(ctx, exec.BusinessID, exec.ID, time.Now().UTC()); err != nil {
			s.logger.Warn("workflow usage billing failed", "business_id", exec.BusinessID, "execution_id", exec.ID, "error", err)
		}
	}

	s.logger.Info("workflow execution finished",
		"correlation_id", exec.CorrelationID,
		"business_id", exec.BusinessID,
		"workflow_id", exec.WorkflowID,
		"workflow_version", exec.WorkflowVersion,
		"execution_id", exec.ID,
		"mode", mode,
		"status", status,
		"error", errMsg,
	)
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

// EmitEvent writes a business event to the outbox. The dedupe key makes
// repeated emits of the same business fact idempotent.
func (s *Service) EmitEvent(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any, dedupeKey string) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode event data: %w", err)
	}
	if dedupeKey == "" {
		dedupeKey = fmt.Sprintf("%s:%s:%s", businessID, eventType, uuid.NewString())
	}
	event := &Event{
		BusinessID: businessID, EventType: eventType,
		Payload: models.JSONB(raw), DedupeKey: dedupeKey,
		Status: "pending", AvailableAt: time.Now().UTC(),
	}
	s.metrics.EventsReceived.Add(1)
	return s.repo.InsertEvent(ctx, event)
}

func (s *Service) ProcessPendingEvents(ctx context.Context, limit int) (int, error) {
	events, err := s.repo.ClaimPendingEvents(ctx, limit)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, event := range events {
		if err := s.processEvent(ctx, &event); err != nil {
			s.metrics.EventsFailed.Add(1)
			_ = s.repo.MarkEventFailed(ctx, event.ID, event.Attempts+1, err.Error())
			s.logger.Error("automation event failed", "event_id", event.ID, "event_type", event.EventType, "business_id", event.BusinessID, "error", err)
			continue
		}
		_ = s.repo.MarkEventProcessed(ctx, event.ID)
		s.metrics.EventsProcessed.Add(1)
		processed++
	}
	return processed, nil
}

func (s *Service) processEvent(ctx context.Context, event *Event) error {
	workflows, err := s.repo.ActiveWorkflowsForEvent(ctx, event.BusinessID)
	if err != nil {
		return err
	}
	var payload map[string]any
	_ = json.Unmarshal(event.Payload, &payload)
	order, _ := payload["order"].(map[string]any)
	if order == nil {
		order = payload
	}
	execCtx := map[string]any{
		"business_id": event.BusinessID.String(),
		"event_type":  event.EventType,
		"event_id":    event.ID.String(),
		"order":       order,
	}
	raw, _ := json.Marshal(execCtx)

	createdAny := false
	for _, w := range workflows {
		graph, err := ParseGraph(w.PublishedGraph)
		if err != nil {
			continue
		}
		if !GraphHasTrigger(graph, event.EventType) {
			continue
		}
		exec := &Execution{
			BusinessID: event.BusinessID, WorkflowID: w.ID,
			WorkflowVersion: w.PublishedVersion, EventID: &event.ID,
			TriggerType: event.EventType, Status: ExecutionQueued, Mode: "live",
			Context: models.JSONB(raw), CorrelationID: event.ID.String(),
		}
		created, err := s.repo.CreateExecutionIfAbsent(ctx, exec)
		if err != nil {
			return err
		}
		if !created {
			s.metrics.EventsDuplicate.Add(1)
			continue
		}
		createdAny = true
		s.runExecution(ctx, exec, graph, s.deps, "live")
	}
	if !createdAny {
		s.metrics.EventsDuplicate.Add(1)
	}
	return nil
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// enrichContext fills customer contact details, tags and the merchant's phone
// from the business's own records. Only rows for this business are read.
func (s *Service) enrichContext(ctx context.Context, businessID uuid.UUID, execCtx map[string]any) {
	order, _ := execCtx["order"].(map[string]any)
	if order == nil {
		return
	}
	var customerID string
	if v, ok := order["customer_id"].(string); ok {
		customerID = v
	}
	if customerID != "" {
		var row struct {
			FirstName string
			LastName  string
			Phone     string
			Email     string
			TagsText  string
		}
		if err := s.repo.DB().WithContext(ctx).Raw(`
			SELECT first_name, last_name,
			       COALESCE(phone, '') AS phone,
			       COALESCE(email, '') AS email,
			       COALESCE(tags::text, '[]') AS tags_text
			FROM customers WHERE id = ? AND business_id = ? LIMIT 1`,
			customerID, businessID).Scan(&row).Error; err != nil {
			s.logger.Warn("workflow customer enrichment failed", "business_id", businessID, "customer_id", customerID, "error", err)
		} else {
			name := strings.TrimSpace(row.FirstName + " " + row.LastName)
			if name != "" {
				order["customer_name"] = name
			}
			if row.Phone != "" {
				order["customer_phone"] = row.Phone
			}
			if row.Email != "" {
				order["customer_email"] = row.Email
			}
			var tags []string
			_ = json.Unmarshal([]byte(row.TagsText), &tags)
			if len(tags) > 0 {
				order["customer_tags"] = tags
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
