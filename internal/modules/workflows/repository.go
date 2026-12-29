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

func (r *Repository) CompleteEventWithJobsForWorker(ctx context.Context, eventID uuid.UUID, businessID uuid.UUID, workerID string, fencingToken int64, specs []BackgroundJobSpec) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ownerCount int64
		if err := tx.Model(&Event{}).
			Where("id=? AND status='processing' AND locked_by=? AND fencing_token=?", eventID, workerID, fencingToken).
			Count(&ownerCount).Error; err != nil {
			return err
		}
		if ownerCount == 0 {
			return fmt.Errorf("event lease lost")
		}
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
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "idempotency_key"}}, DoNothing: true}).Create(&job).Error; err != nil {
				return err
			}
		}
		result := tx.Model(&Event{}).
			Where("id=? AND status='processing' AND locked_by=? AND fencing_token=?", eventID, workerID, fencingToken).
			Updates(map[string]any{
				"status": "processed", "processed_at": now, "last_error": "",
				"locked_by": "", "locked_at": nil, "lease_expires_at": nil,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("event lease lost")
		}
		return nil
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
	return r.ClaimPendingEventsForWorker(ctx, "event-worker-"+uuid.NewString(), limit, 2*time.Minute)
}

func (r *Repository) ClaimPendingEventsForWorker(ctx context.Context, workerID string, limit int, lease time.Duration) ([]Event, error) {
	if limit <= 0 {
		limit = 20
	}
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	now := time.Now().UTC()
	leaseUntil := now.Add(lease)
	var events []Event
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw(`
			WITH candidates AS (
			    SELECT id
			      FROM automation_events
			     WHERE (
			        status='pending'
			        AND available_at <= ?
			        AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
			        AND attempt_count < max_attempts
			     ) OR (
			        status='processing'
			        AND lease_expires_at IS NOT NULL
			        AND lease_expires_at < ?
			        AND attempt_count < max_attempts
			     )
			     ORDER BY created_at ASC
			     FOR UPDATE SKIP LOCKED
			     LIMIT ?
			)
			UPDATE automation_events e
			   SET status='processing',
			       locked_by=?,
			       locked_at=?,
			       lease_expires_at=?,
			       fencing_token=e.fencing_token+1,
			       attempt_count=e.attempt_count+1,
			       next_attempt_at=NULL
			  FROM candidates c
			 WHERE e.id=c.id
			RETURNING e.*`,
			now, now, now, limit, workerID, now, leaseUntil,
		).Scan(&events).Error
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

func (r *Repository) RenewEventLease(ctx context.Context, eventID uuid.UUID, workerID string, fencingToken int64, lease time.Duration) error {
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&Event{}).
		Where("id=? AND status='processing' AND locked_by=? AND fencing_token=?", eventID, workerID, fencingToken).
		Updates(map[string]any{"lease_expires_at": now.Add(lease), "locked_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("event lease lost")
	}
	return nil
}

func (r *Repository) MarkEventProcessedForWorker(ctx context.Context, eventID uuid.UUID, workerID string, fencingToken int64) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&Event{}).
		Where("id=? AND status='processing' AND locked_by=? AND fencing_token=?", eventID, workerID, fencingToken).
		Updates(map[string]any{
			"status": "processed", "processed_at": now, "last_error": "",
			"locked_by": "", "locked_at": nil, "lease_expires_at": nil,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("event lease lost")
	}
	return nil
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
	return r.claimBackgroundJobs(ctx, workerID, "", limit, lease)
}

// ClaimBackgroundJobsOfKind claims only jobs of one kind. Separate worker pools
// use it so a slow AI job can never block paid-order, summary or email jobs.
func (r *Repository) ClaimBackgroundJobsOfKind(ctx context.Context, workerID, kind string, limit int, lease time.Duration) ([]BackgroundJob, error) {
	return r.claimBackgroundJobs(ctx, workerID, kind, limit, lease)
}

func (r *Repository) claimBackgroundJobs(ctx context.Context, workerID, kind string, limit int, lease time.Duration) ([]BackgroundJob, error) {
	if limit <= 0 {
		limit = 20
	}
	now := time.Now().UTC()
	leaseExpires := now.Add(lease)
	var jobs []BackgroundJob
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("(status = 'pending' AND run_after <= ?) OR (status = 'running' AND lease_expires_at IS NOT NULL AND lease_expires_at <= ?)", now, now)
		if kind != "" {
			q = q.Where("kind = ?", kind)
		}
		if err := q.Order("run_after ASC, created_at ASC").Limit(limit).Find(&jobs).Error; err != nil {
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

// ListDeadBackgroundJobs returns jobs that exhausted their attempts so an
// operator can inspect and replay them.
func (r *Repository) ListDeadBackgroundJobs(ctx context.Context, businessID uuid.UUID, limit int) ([]BackgroundJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var jobs []BackgroundJob
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND status = ?", businessID, BackgroundJobDead).
		Order("updated_at DESC").Limit(limit).Find(&jobs).Error
	if err != nil {
		return nil, fmt.Errorf("list dead background jobs: %w", err)
	}
	return jobs, nil
}

// ReplayBackgroundJob puts one dead job back in the pending queue with a fresh
// attempt budget. It reports false when the job is not dead or not found.
func (r *Repository) ReplayBackgroundJob(ctx context.Context, businessID, jobID uuid.UUID) (bool, error) {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&BackgroundJob{}).
		Where("id = ? AND business_id = ? AND status = ?", jobID, businessID, BackgroundJobDead).
		Updates(map[string]any{
			"status": BackgroundJobPending, "attempts": 0, "run_after": now,
			"locked_at": nil, "locked_by": "", "lease_expires_at": nil,
			"completed_at": nil, "last_error": "", "updated_at": now,
		})
	if result.Error != nil {
		return false, fmt.Errorf("replay background job: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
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
	now := time.Now().UTC()
	var event Event
	if err := r.db.WithContext(ctx).Where("id=?", eventID).Take(&event).Error; err != nil {
		return err
	}
	if attempts >= event.MaxAttempts {
		return r.db.WithContext(ctx).Model(&Event{}).Where("id=?", eventID).
			Updates(map[string]any{
				"status": "dead_letter", "attempts": attempts, "attempt_count": attempts,
				"last_error": message, "dead_lettered_at": now, "locked_by": "",
				"lease_expires_at": nil,
			}).Error
	}
	return r.db.WithContext(ctx).Model(&Event{}).Where("id = ?", eventID).
		Updates(map[string]any{
			"status": "pending", "attempts": attempts, "attempt_count": attempts,
			"last_error": message, "available_at": now.Add(backoff),
			"next_attempt_at": now.Add(backoff), "locked_by": "",
			"locked_at": nil, "lease_expires_at": nil,
		}).Error
}

func (r *Repository) MarkEventFailedForWorker(ctx context.Context, eventID uuid.UUID, workerID string, fencingToken int64, attempts int, message string) error {
	var event Event
	err := r.db.WithContext(ctx).
		Where("id=? AND status='processing' AND locked_by=? AND fencing_token=?", eventID, workerID, fencingToken).
		Take(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("event lease lost")
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	backoff := time.Duration(1<<min(attempts, 6)) * time.Second
	if attempts >= event.MaxAttempts {
		return r.db.WithContext(ctx).Model(&Event{}).
			Where("id=? AND status='processing' AND locked_by=? AND fencing_token=?", eventID, workerID, fencingToken).
			Updates(map[string]any{
				"status": "dead_letter", "attempt_count": attempts, "attempts": attempts,
				"last_error": message, "dead_lettered_at": now,
				"locked_by": "", "lease_expires_at": nil,
			}).Error
	}
	return r.db.WithContext(ctx).Model(&Event{}).
		Where("id=? AND status='processing' AND locked_by=? AND fencing_token=?", eventID, workerID, fencingToken).
		Updates(map[string]any{
			"status": "pending", "attempt_count": attempts, "attempts": attempts,
			"last_error": message, "available_at": now.Add(backoff),
			"next_attempt_at": now.Add(backoff), "locked_by": "",
			"locked_at": nil, "lease_expires_at": nil,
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

func (r *Repository) ClaimExecution(ctx context.Context, workerID string, lease time.Duration) (*Execution, error) {
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	now := time.Now().UTC()
	var execution Execution
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw(`
			WITH candidate AS (
			    SELECT id
			      FROM automation_executions
			     WHERE (
			        status IN ('queued','running','waiting','failed')
			        AND (
			            status='waiting' AND wait_until <= ?
			         OR status IN ('queued','running','failed') 
			         OR (lease_expires_at IS NOT NULL AND lease_expires_at < ?)
			        )
			        AND cancellation_requested_at IS NULL
			        AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
			        AND attempt_count < max_attempts
			     )
			     ORDER BY created_at ASC
			     FOR UPDATE SKIP LOCKED
			     LIMIT 1
			)
			UPDATE automation_executions e
			   SET status='running',
			       locked_by=?,
			       locked_at=?,
			       lease_expires_at=?,
			       fencing_token=e.fencing_token+1,
			       attempt_count=e.attempt_count+1
			  FROM candidate c
			 WHERE e.id=c.id
			RETURNING e.*`,
			now, now, now, workerID, now, now.Add(lease),
		).Scan(&execution).Error
	})
	if err != nil {
		return nil, err
	}
	if execution.ID == uuid.Nil {
		return nil, nil
	}
	runs, err := r.ListNodeExecutions(ctx, execution.ID)
	if err == nil {
		execution.NodeRuns = runs
	}
	return &execution, nil
}

func (r *Repository) StartExecutionLease(ctx context.Context, executionID uuid.UUID, workerID string, lease time.Duration) (int64, error) {
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	now := time.Now().UTC()
	var row struct {
		FencingToken int64 `gorm:"column:fencing_token"`
	}
	result := r.db.WithContext(ctx).Raw(`
		UPDATE automation_executions
		   SET locked_by=?,
		       locked_at=?,
		       lease_expires_at=?,
		       fencing_token=fencing_token+1,
		       status='running',
		       next_attempt_at=NULL
		 WHERE id=? AND cancellation_requested_at IS NULL
		   AND status IN ('pending','queued','waiting','failed','running')
		RETURNING fencing_token`,
		workerID, now, now.Add(lease), executionID,
	).Scan(&row)
	if result.Error != nil {
		return 0, result.Error
	}
	if row.FencingToken == 0 {
		return 0, fmt.Errorf("execution cannot be started")
	}
	return row.FencingToken, nil
}

func (r *Repository) RenewExecutionLease(ctx context.Context, executionID uuid.UUID, workerID string, fencingToken int64, lease time.Duration) error {
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&Execution{}).
		Where("id=? AND locked_by=? AND fencing_token=? AND cancellation_requested_at IS NULL",
			executionID, workerID, fencingToken).
		Updates(map[string]any{"lease_expires_at": now.Add(lease), "locked_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("execution lease lost")
	}
	return nil
}

func (r *Repository) ScheduleExecutionWait(ctx context.Context, executionID uuid.UUID, workerID string, fencingToken int64, waitNodeID string, resumeAt time.Time) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&Execution{}).
		Where("id=? AND locked_by=? AND fencing_token=? AND status='running'", executionID, workerID, fencingToken).
		Updates(map[string]any{
			"status":           "waiting",
			"wait_until":       resumeAt,
			"wait_node_id":     waitNodeID,
			"locked_by":        "",
			"lease_expires_at": nil,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("execution lease lost")
	}
	_ = now
	return nil
}

func (r *Repository) RequestExecutionCancellation(ctx context.Context, businessID, executionID uuid.UUID) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&Execution{}).
		Where("id=? AND business_id=? AND status IN ?", executionID, businessID,
			[]ExecutionStatus{ExecutionPending, ExecutionQueued, ExecutionRunning, ExecutionWaiting, ExecutionFailed}).
		Updates(map[string]any{
			"cancellation_requested_at": now,
			"status":                    ExecutionCancelled,
			"finished_at":               now,
			"locked_by":                 "",
			"lease_expires_at":          nil,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("execution cannot be cancelled")
	}
	return nil
}

func (r *Repository) ExecutionCancellationRequested(ctx context.Context, executionID uuid.UUID) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&Execution{}).
		Where("id=? AND cancellation_requested_at IS NOT NULL", executionID).Count(&count).Error
	return count > 0, err
}

func (r *Repository) ScheduleExecutionWaitWithJob(ctx context.Context, executionID uuid.UUID, businessID uuid.UUID, workerID string, fencingToken int64, waitNodeID, resumeNodeID string, resumeAt time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		result := tx.Model(&Execution{}).
			Where("id=? AND business_id=? AND locked_by=? AND fencing_token=? AND status='running'", executionID, businessID, workerID, fencingToken).
			Updates(map[string]any{
				"status":           "waiting",
				"wait_until":       resumeAt,
				"wait_node_id":     waitNodeID,
				"next_attempt_at":  resumeAt,
				"locked_by":        "",
				"lease_expires_at": nil,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("execution lease lost")
		}
		payload, _ := json.Marshal(map[string]any{
			"execution_id":   executionID.String(),
			"resume_node_id": resumeNodeID,
			"wait_node_id":   waitNodeID,
		})
		job := BackgroundJob{
			BusinessID:     businessID,
			Kind:           "workflow.resume",
			Payload:        models.JSONB(payload),
			Status:         BackgroundJobPending,
			IdempotencyKey: "workflow.resume:" + executionID.String(),
			MaxAttempts:    10,
			RunAfter:       resumeAt,
		}
		_ = now
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "idempotency_key"}}, DoNothing: true}).Create(&job).Error; err != nil {
			return err
		}
		return nil
	})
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
