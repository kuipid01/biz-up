package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/dbtx"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) DB() *gorm.DB { return r.db }

// BusinessActive reports whether the workspace still accepts new automation
// work. Pending-deletion, suspended and closed workspaces return false.
func (r *Repository) BusinessActive(ctx context.Context, businessID uuid.UUID) (bool, error) {
	var count int64
	if err := r.db.WithContext(ctx).Table("businesses").
		Where("id = ? AND status = ? AND deleted_at IS NULL", businessID, "active").
		Count(&count).Error; err != nil {
		return false, fmt.Errorf("check business active: %w", err)
	}
	return count > 0, nil
}

// ─── Workflows ───────────────────────────────────────────────────────────────

func (r *Repository) CreateWorkflow(ctx context.Context, w *Workflow) error {
	if w.ID == uuid.Nil {
		w.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(w).Error; err != nil {
		return fmt.Errorf("create workflow: %w", err)
	}
	return nil
}

func (r *Repository) ListWorkflows(ctx context.Context, businessID uuid.UUID, status string) ([]Workflow, error) {
	var list []Workflow
	q := r.db.WithContext(ctx).Where("business_id = ?", businessID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if err := q.Order("updated_at DESC").Find(&list).Error; err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	return list, nil
}

func (r *Repository) GetWorkflow(ctx context.Context, businessID, workflowID uuid.UUID) (*Workflow, error) {
	var w Workflow
	err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", workflowID, businessID).
		First(&w).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("workflow not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get workflow: %w", err)
	}
	return &w, nil
}

func (r *Repository) UpdateDraft(ctx context.Context, businessID, workflowID uuid.UUID, updates map[string]any) (*Workflow, error) {
	res := r.db.WithContext(ctx).Model(&Workflow{}).
		Where("id = ? AND business_id = ?", workflowID, businessID).
		Updates(updates)
	if res.Error != nil {
		return nil, fmt.Errorf("update workflow: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, apperrors.NotFound(fmt.Errorf("workflow not found"))
	}
	return r.GetWorkflow(ctx, businessID, workflowID)
}

func (r *Repository) DeleteWorkflow(ctx context.Context, businessID, workflowID uuid.UUID) error {
	db := dbtx.DB(ctx, r.db)
	if db == nil {
		return fmt.Errorf("workflow database is not configured")
	}
	res := db.
		Where("id = ? AND business_id = ?", workflowID, businessID).
		Delete(&Workflow{})
	if res.Error != nil {
		return fmt.Errorf("delete workflow: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("workflow not found"))
	}
	return nil
}

func (r *Repository) PublishWorkflow(ctx context.Context, businessID, workflowID uuid.UUID, version int, graph Graph, createdBy *uuid.UUID) error {
	raw, err := json.Marshal(graph)
	if err != nil {
		return fmt.Errorf("encode published graph: %w", err)
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		v := WorkflowVersion{
			WorkflowID: workflowID, BusinessID: businessID,
			Version: version, Graph: models.JSONB(raw), CreatedBy: createdBy,
		}
		if err := tx.Create(&v).Error; err != nil {
			return fmt.Errorf("create workflow version: %w", err)
		}
		return tx.Model(&Workflow{}).
			Where("id = ? AND business_id = ?", workflowID, businessID).
			Updates(map[string]any{
				"published_version": version,
				"published_graph":   models.JSONB(raw),
				"status":            StatusActive,
			}).Error
	})
}

func (r *Repository) SetStatus(ctx context.Context, businessID, workflowID uuid.UUID, status Status) error {
	res := r.db.WithContext(ctx).Model(&Workflow{}).
		Where("id = ? AND business_id = ?", workflowID, businessID).
		Update("status", status)
	if res.Error != nil {
		return fmt.Errorf("set workflow status: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("workflow not found"))
	}
	return nil
}

func (r *Repository) GetPublishedVersion(ctx context.Context, businessID, workflowID uuid.UUID, version int) (*WorkflowVersion, error) {
	var v WorkflowVersion
	err := r.db.WithContext(ctx).
		Where("workflow_id = ? AND business_id = ? AND version = ?", workflowID, businessID, version).
		First(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("workflow version not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get workflow version: %w", err)
	}
	return &v, nil
}

func (r *Repository) ActiveWorkflowsForEvent(ctx context.Context, businessID uuid.UUID) ([]Workflow, error) {
	var list []Workflow
	if err := r.db.WithContext(ctx).
		Where("business_id = ? AND status = ? AND published_version > 0", businessID, StatusActive).
		Find(&list).Error; err != nil {
		return nil, fmt.Errorf("list active workflows: %w", err)
	}
	return list, nil
}

func (r *Repository) IncrementWorkflowRun(ctx context.Context, workflowID uuid.UUID, at time.Time) error {
	return r.db.WithContext(ctx).Model(&Workflow{}).
		Where("id = ?", workflowID).
		Updates(map[string]any{
			"execution_count": gorm.Expr("execution_count + 1"),
			"last_run_at":     at,
		}).Error
}

// ─── Riders ──────────────────────────────────────────────────────────────────

func (r *Repository) CountActiveRiders(ctx context.Context, businessID uuid.UUID) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Rider{}).
		Where("business_id = ? AND is_active = true AND is_available = true", businessID).
		Count(&n).Error
	return n, err
}

func encodeRider(rider *Rider) {
	zones, _ := json.Marshal(rider.ZoneIDList)
	names, _ := json.Marshal(rider.ZoneNameList)
	rider.ZoneIDs = models.JSONB(zones)
	rider.Zones = models.JSONB(names)
}

func decodeRider(rider *Rider) {
	_ = json.Unmarshal(rider.ZoneIDs, &rider.ZoneIDList)
	_ = json.Unmarshal(rider.Zones, &rider.ZoneNameList)
	if rider.ZoneIDList == nil {
		rider.ZoneIDList = []string{}
	}
	if rider.ZoneNameList == nil {
		rider.ZoneNameList = []string{}
	}
}

// ─── Providers ───────────────────────────────────────────────────────────────

func (r *Repository) ListProviders(ctx context.Context, businessID uuid.UUID) ([]Provider, error) {
	var list []Provider
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).Order("name ASC").Find(&list).Error; err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	return list, nil
}

func (r *Repository) EnsureProvider(ctx context.Context, businessID uuid.UUID, slug, name string) (*Provider, error) {
	p := Provider{BusinessID: businessID, Slug: slug, Name: name}
	if err := r.db.WithContext(ctx).
		Where("business_id = ? AND slug = ?", businessID, slug).
		FirstOrCreate(&p).Error; err != nil {
		return nil, fmt.Errorf("ensure provider: %w", err)
	}
	return &p, nil
}

func (r *Repository) SetProviderConnected(ctx context.Context, businessID uuid.UUID, slug, name string, connected bool) (*Provider, error) {
	p, err := r.EnsureProvider(ctx, businessID, slug, name)
	if err != nil {
		return nil, err
	}
	if err := r.db.WithContext(ctx).Model(p).Update("is_connected", connected).Error; err != nil {
		return nil, fmt.Errorf("set provider connection: %w", err)
	}
	return p, nil
}

func (r *Repository) SetProviderConnection(ctx context.Context, businessID uuid.UUID, slug, name string, connected bool, config map[string]any) (*Provider, error) {
	p, err := r.EnsureProvider(ctx, businessID, slug, name)
	if err != nil {
		return nil, err
	}
	updates := map[string]any{"is_connected": connected}
	if config != nil {
		encoded, err := json.Marshal(config)
		if err != nil {
			return nil, fmt.Errorf("encode provider config: %w", err)
		}
		updates["config"] = models.JSONB(encoded)
	}
	if err := r.db.WithContext(ctx).Model(p).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("set provider connection: %w", err)
	}
	p.IsConnected = connected
	if config != nil {
		encoded, _ := json.Marshal(config)
		p.Config = models.JSONB(encoded)
	}
	return p, nil
}

// MergeProviderConfigValue updates one config key without replacing the
// credentials or setup values another request may have just written.
func (r *Repository) MergeProviderConfigValue(ctx context.Context, businessID uuid.UUID, slug, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode provider config value: %w", err)
	}
	if err := r.db.WithContext(ctx).Model(&Provider{}).
		Where("business_id = ? AND slug = ?", businessID, slug).
		// jsonb_build_object takes "any" arguments, so without the text cast
		// PostgreSQL cannot infer the key parameter's type (SQLSTATE 42P18).
		Update("config", gorm.Expr("COALESCE(config, '{}'::jsonb) || jsonb_build_object(?::text, ?::jsonb)", key, string(encoded))).Error; err != nil {
		return fmt.Errorf("update provider config: %w", err)
	}
	return nil
}

func (r *Repository) GetProvider(ctx context.Context, businessID uuid.UUID, slug string) (*Provider, error) {
	var p Provider
	if err := r.db.WithContext(ctx).
		Where("business_id = ? AND slug = ?", businessID, slug).
		First(&p).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("load provider: %w", err)
	}
	return &p, nil
}

func (r *Repository) MarkProviderTested(ctx context.Context, businessID uuid.UUID, slug, name string) (*Provider, error) {
	p, err := r.EnsureProvider(ctx, businessID, slug, name)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if err := r.db.WithContext(ctx).Model(p).Update("last_tested_at", now).Error; err != nil {
		return nil, fmt.Errorf("mark provider tested: %w", err)
	}
	p.LastTestedAt = &now
	return p, nil
}

func (r *Repository) CountConnectedProviders(ctx context.Context, businessID uuid.UUID) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Provider{}).
		Where("business_id = ? AND is_connected = true", businessID).
		Count(&n).Error
	return n, err
}

// ─── Events ──────────────────────────────────────────────────────────────────

// InsertEvent writes an outbox row and reports whether it was newly created.
// A false result means the dedupe key already existed, so the caller can log a
// duplicate rather than pretending a new event was queued.
func (r *Repository) InsertEvent(ctx context.Context, event *Event) (bool, error) {
	if event.ID == uuid.Nil {
		event.ID = uuid.New()
	}
	if event.AvailableAt.IsZero() {
		event.AvailableAt = time.Now().UTC()
	}
	db := dbtx.DB(ctx, r.db)
	if db == nil {
		return false, fmt.Errorf("workflow database is not configured")
	}
	res := db.
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "dedupe_key"}}, DoNothing: true}).
		Create(event)
	if res.Error != nil {
		return false, fmt.Errorf("insert automation event: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// EventByDedupeKey loads the already-persisted event so a duplicate log can
// reference the real event id and status.
func (r *Repository) EventByDedupeKey(ctx context.Context, dedupeKey string) (*Event, error) {
	var event Event
	err := r.db.WithContext(ctx).Where("dedupe_key = ?", dedupeKey).First(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find automation event by dedupe key: %w", err)
	}
	return &event, nil
}

func (r *Repository) ClaimPendingEvents(ctx context.Context, limit int) ([]Event, error) {
	var events []Event
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE SKIP LOCKED"}).
			Where("status = 'pending' AND available_at <= NOW()").
			Order("created_at ASC").Limit(limit).
			Find(&events).Error; err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		ids := make([]uuid.UUID, 0, len(events))
		for _, e := range events {
			ids = append(ids, e.ID)
		}
		return tx.Model(&Event{}).Where("id IN ?", ids).Update("status", "processing").Error
	})
	if err != nil {
		return nil, fmt.Errorf("claim events: %w", err)
	}
	return events, nil
}

func (r *Repository) MarkEventProcessed(ctx context.Context, eventID uuid.UUID) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Model(&Event{}).Where("id = ?", eventID).
		Updates(map[string]any{"status": "processed", "processed_at": now, "last_error": ""}).Error
}

type BackgroundJobSpec struct {
	Kind           string
	Payload        models.JSONB
	IdempotencyKey string
	MaxAttempts    int
	RunAfter       time.Time
}

// CompleteEventWithJobs atomically commits downstream work and completion of
// the source outbox event. Neither durable handoff can happen without the other.
func (r *Repository) CompleteEventWithJobs(ctx context.Context, eventID uuid.UUID, businessID uuid.UUID, specs []BackgroundJobSpec) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, spec := range specs {
			if spec.Kind == "" || spec.IdempotencyKey == "" {
				return fmt.Errorf("background job kind and idempotency key are required")
			}
			maxAttempts := spec.MaxAttempts
			if maxAttempts <= 0 {
				maxAttempts = 5
			}
			runAfter := spec.RunAfter
			if runAfter.IsZero() {
				runAfter = now
			}
			sourceEventID := eventID
			job := BackgroundJob{
				BusinessID: businessID, SourceEventID: &sourceEventID,
				Kind: spec.Kind, Payload: spec.Payload,
				Status: BackgroundJobPending, IdempotencyKey: spec.IdempotencyKey,
				MaxAttempts: maxAttempts, RunAfter: runAfter,
			}
			res := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "idempotency_key"}}, DoNothing: true}).Create(&job)
			if res.Error != nil {
				return fmt.Errorf("create background job: %w", res.Error)
			}
		}
		result := tx.Model(&Event{}).Where("id = ?", eventID).
			Updates(map[string]any{"status": "processed", "processed_at": now, "last_error": ""})
		if result.Error != nil {
			return fmt.Errorf("mark event processed: %w", result.Error)
		}
		return nil
	})
}

func (r *Repository) ClaimBackgroundJobs(ctx context.Context, workerID string, limit int, lease time.Duration) ([]BackgroundJob, error) {
	if limit <= 0 {
		limit = 20
	}
	now := time.Now().UTC()
	leaseExpires := now.Add(lease)
	var jobs []BackgroundJob
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("status = 'pending' AND run_after <= ?", now).
			Or("status = 'running' AND lease_expires_at IS NOT NULL AND lease_expires_at <= ?", now).
			Order("run_after ASC, created_at ASC").Limit(limit).Find(&jobs).Error; err != nil {
			return err
		}
		if len(jobs) == 0 {
			return nil
		}
		ids := make([]uuid.UUID, 0, len(jobs))
		for i := range jobs {
			ids = append(ids, jobs[i].ID)
		}
		if err := tx.Model(&BackgroundJob{}).Where("id IN ?", ids).Updates(map[string]any{
			"status": "running", "locked_at": now, "locked_by": workerID,
			"lease_expires_at": leaseExpires, "attempts": gorm.Expr("attempts + 1"),
			"started_at": now, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		return tx.Where("id IN ?", ids).Find(&jobs).Error
	})
	if err != nil {
		return nil, fmt.Errorf("claim background jobs: %w", err)
	}
	return jobs, nil
}

func (r *Repository) CompleteBackgroundJob(ctx context.Context, jobID uuid.UUID, workerID string) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&BackgroundJob{}).
		Where("id = ? AND status = 'running' AND locked_by = ?", jobID, workerID).
		Updates(map[string]any{
			"status": "completed", "completed_at": now, "locked_at": nil,
			"locked_by": "", "lease_expires_at": nil, "last_error": "", "updated_at": now,
		})
	if result.Error != nil {
		return fmt.Errorf("complete background job: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("background job lease was lost")
	}
	return nil
}

func (r *Repository) FailBackgroundJob(ctx context.Context, jobID uuid.UUID, workerID string, permanent bool, message string, retryAfter time.Duration) error {
	now := time.Now().UTC()
	var job BackgroundJob
	if err := r.db.WithContext(ctx).Where("id = ? AND locked_by = ?", jobID, workerID).Take(&job).Error; err != nil {
		return fmt.Errorf("load background job: %w", err)
	}
	status := BackgroundJobPending
	runAfter := now.Add(retryAfter)
	lockedAt := (*time.Time)(nil)
	lockedBy := ""
	leaseExpires := (*time.Time)(nil)
	completedAt := (*time.Time)(nil)
	if permanent || job.Attempts >= job.MaxAttempts {
		status = BackgroundJobDead
		runAfter = now
		completedAt = &now
	}
	result := r.db.WithContext(ctx).Model(&BackgroundJob{}).
		Where("id = ? AND status = 'running' AND locked_by = ?", jobID, workerID).
		Updates(map[string]any{
			"status": status, "run_after": runAfter, "locked_at": lockedAt,
			"locked_by": lockedBy, "lease_expires_at": leaseExpires,
			"completed_at": completedAt, "last_error": message, "updated_at": now,
		})
	if result.Error != nil {
		return fmt.Errorf("fail background job: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("background job lease was lost")
	}
	return nil
}

func (r *Repository) MarkEventFailed(ctx context.Context, eventID uuid.UUID, attempts int, message string) error {
	backoff := time.Duration(1<<min(attempts, 6)) * time.Second
	return r.db.WithContext(ctx).Model(&Event{}).Where("id = ?", eventID).
		Updates(map[string]any{
			"status":       "pending",
			"attempts":     attempts,
			"last_error":   message,
			"available_at": time.Now().UTC().Add(backoff),
		}).Error
}

// ─── Executions ──────────────────────────────────────────────────────────────

func (r *Repository) CreateExecutionIfAbsent(ctx context.Context, e *Execution) (bool, error) {
	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	res := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}, {Name: "workflow_id"}}, DoNothing: true}).
		Create(e)
	if res.Error != nil {
		return false, fmt.Errorf("create execution: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

func (r *Repository) GetExecution(ctx context.Context, businessID, executionID uuid.UUID) (*Execution, error) {
	var e Execution
	err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", executionID, businessID).
		First(&e).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("execution not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get execution: %w", err)
	}
	runs, err := r.ListNodeExecutions(ctx, executionID)
	if err != nil {
		return nil, err
	}
	e.NodeRuns = runs
	return &e, nil
}

func (r *Repository) ListNodeExecutions(ctx context.Context, executionID uuid.UUID) ([]NodeExecution, error) {
	var runs []NodeExecution
	if err := r.db.WithContext(ctx).
		Where("execution_id = ?", executionID).
		Order("started_at ASC NULLS LAST, id ASC").
		Find(&runs).Error; err != nil {
		return nil, fmt.Errorf("list node executions: %w", err)
	}
	return runs, nil
}

func (r *Repository) ListExecutions(ctx context.Context, businessID uuid.UUID, workflowID uuid.UUID, status string, limit, offset int) ([]Execution, int64, error) {
	var list []Execution
	var total int64
	q := r.db.WithContext(ctx).Model(&Execution{}).Where("business_id = ?", businessID)
	if workflowID != uuid.Nil {
		q = q.Where("workflow_id = ?", workflowID)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count executions: %w", err)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&list).Error; err != nil {
		return nil, 0, fmt.Errorf("list executions: %w", err)
	}
	return list, total, nil
}

func (r *Repository) UpdateExecutionStatus(ctx context.Context, executionID uuid.UUID, status ExecutionStatus, message string) error {
	// Always write error so a successful retry clears the previous failure.
	updates := map[string]any{"status": status, "error": message}
	if status == ExecutionRunning {
		updates["started_at"] = time.Now().UTC()
	}
	if status == ExecutionCompleted || status == ExecutionFailed || status == ExecutionCancelled {
		updates["finished_at"] = time.Now().UTC()
	}
	return r.db.WithContext(ctx).Model(&Execution{}).Where("id = ?", executionID).Updates(updates).Error
}

func (r *Repository) CreateNodeExecution(ctx context.Context, node *NodeExecution) error {
	if node.ID == uuid.Nil {
		node.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(node).Error; err != nil {
		return fmt.Errorf("create node execution: %w", err)
	}
	return nil
}

func (r *Repository) ClearNodeExecutions(ctx context.Context, executionID uuid.UUID) error {
	return r.db.WithContext(ctx).Where("execution_id = ?", executionID).Delete(&NodeExecution{}).Error
}

// DeleteUnfinishedNodeExecutions keeps completed steps for audit and resume,
// removing only the failed attempt that is about to be retried.
func (r *Repository) DeleteUnfinishedNodeExecutions(ctx context.Context, executionID uuid.UUID) error {
	return r.db.WithContext(ctx).
		Where("execution_id = ? AND status <> ?", executionID, NodeCompleted).
		Delete(&NodeExecution{}).Error
}

func (r *Repository) UpdateExecutionContext(ctx context.Context, executionID uuid.UUID, context models.JSONB) error {
	return r.db.WithContext(ctx).Model(&Execution{}).
		Where("id = ?", executionID).
		Update("context", context).Error
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
