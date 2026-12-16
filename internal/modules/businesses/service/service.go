package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/access"
	"github.com/kuipid01/bizup/internal/platform/cache"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

type Repository interface {
	ActiveMembership(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	WorkspaceMembership(context.Context, uuid.UUID, uuid.UUID) (*models.Business, *models.BusinessMember, error)
	CanManage(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	ByIDForUser(context.Context, uuid.UUID, uuid.UUID) (*models.Business, error)
	ListForUser(context.Context, uuid.UUID) ([]models.Business, error)
	CreateOwned(context.Context, uuid.UUID, *models.Business) error
	CountOwned(context.Context, uuid.UUID) (int64, error)
	UpdateBusiness(context.Context, uuid.UUID, map[string]any) (*models.Business, error)
	DeleteBusiness(context.Context, uuid.UUID) error
	ListPendingDeletionsForOwner(context.Context, uuid.UUID, int) ([]models.Business, error)
	DueForDeletion(context.Context, time.Time, int) ([]models.Business, error)
	FinalizeBusinessDeletion(context.Context, uuid.UUID, time.Time) error
	ExportBusinessData(context.Context, uuid.UUID) (map[string]any, error)
	AddMember(context.Context, *models.BusinessMember) error
	MemberUserIDs(context.Context, uuid.UUID) ([]uuid.UUID, error)
	BeginDeletion(context.Context, uuid.UUID, uuid.UUID, time.Time, time.Time) (*models.Business, error)
	RestoreDeletion(context.Context, uuid.UUID, time.Time) (*models.Business, error)
	RecordLifecycleEvent(context.Context, *models.DataLifecycleEvent) error
	CreateExport(context.Context, *models.WorkspaceExport) error
	ExportByID(context.Context, uuid.UUID, uuid.UUID) (*models.WorkspaceExport, error)
	PendingExports(context.Context, time.Time, int) ([]models.WorkspaceExport, error)
	ClaimExport(context.Context, uuid.UUID, time.Time) (bool, error)
	CompleteExport(context.Context, uuid.UUID, string, int64, time.Time, time.Time) error
	FailExport(context.Context, uuid.UUID, string, time.Time) error
	MarkExportExpired(context.Context, uuid.UUID, time.Time) error
	RecordExportDownload(context.Context, uuid.UUID, time.Time) error
	ExpireExports(context.Context, time.Time) ([]models.WorkspaceExport, error)
	DueCleanupJobs(context.Context, time.Time, int) ([]models.MediaCleanupJob, error)
	CompleteCleanupJob(context.Context, uuid.UUID, time.Time) error
	RetryCleanupJob(context.Context, uuid.UUID, int, string, time.Time, time.Time) error
	FailCleanupJob(context.Context, uuid.UUID, int, string, time.Time) error
	ExportTables(context.Context, uuid.UUID) (map[string][]map[string]any, error)
}

type WorkspacePolicy interface {
	WorkspaceAllowance(context.Context, uuid.UUID) (limit int, planName string, subscribed bool, err error)
}

type Service struct {
	repository      Repository
	workspacePolicy WorkspacePolicy
	cache           *cache.Client
	now             func() time.Time
	exportDir       string
	mediaDeleters   []media.Deleter
}

func New(repository Repository) *Service {
	return &Service{
		repository: repository,
		now:        func() time.Time { return time.Now().UTC() },
		exportDir:  filepath.Join(os.TempDir(), "biztika-exports"),
	}
}

// SetClock replaces the service clock. Tests use it to cross the seven-day
// recovery window without waiting.
func (service *Service) SetClock(now func() time.Time) {
	if now != nil {
		service.now = now
	}
}

// SetExportDirectory sets where generated export ZIP files are stored.
func (service *Service) SetExportDirectory(directory string) {
	if strings.TrimSpace(directory) != "" {
		service.exportDir = directory
	}
}

// AddMediaDeleter adds a media store that can remove external objects during
// workspace purge or customer deletion cleanup.
func (service *Service) AddMediaDeleter(deleter media.Deleter) {
	if deleter != nil {
		service.mediaDeleters = append(service.mediaDeleters, deleter)
	}
}

// SetCache wires the shared cache for resolved memberships. A nil client keeps
// the direct database path used by unit tests.
func (service *Service) SetCache(client *cache.Client) {
	service.cache = client
}

// SetWorkspacePolicy wires the billing service after startup. It is kept as an
// interface so workspace creation does not depend on the billing module.
func (service *Service) SetWorkspacePolicy(policy WorkspacePolicy) {
	service.workspacePolicy = policy
}

type WorkspaceAllowance struct {
	Owned      int64  `json:"owned"`
	Limit      int    `json:"limit"`
	PlanName   string `json:"plan_name"`
	Subscribed bool   `json:"subscribed"`
}

func (service *Service) WorkspaceAllowance(ctx context.Context, userID uuid.UUID) (WorkspaceAllowance, error) {
	owned, err := service.repository.CountOwned(ctx, userID)
	if err != nil {
		return WorkspaceAllowance{}, err
	}
	result := WorkspaceAllowance{Owned: owned}
	if service.workspacePolicy == nil {
		return result, nil
	}
	limit, planName, subscribed, err := service.workspacePolicy.WorkspaceAllowance(ctx, userID)
	if err != nil {
		return WorkspaceAllowance{}, err
	}
	result.Limit = limit
	result.PlanName = planName
	result.Subscribed = subscribed
	return result, nil
}

func (service *Service) CanAccess(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	workspace, err := service.ResolveWorkspace(ctx, userID, businessID)
	if err != nil {
		return false, fmt.Errorf("authorize business access: %w", err)
	}
	return activeWorkspace(workspace), nil
}

// ResolveWorkspace is the source of truth for business access. It deliberately
// returns inactive memberships so middleware can tell "not a member" from
// "membership is suspended or not activated yet". The result is cached per
// business and user; staff and role changes delete the key.
func (service *Service) ResolveWorkspace(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*access.WorkspaceAccess, error) {
	load := func(ctx context.Context) (*access.WorkspaceAccess, bool, error) {
		workspace, err := service.resolveWorkspaceFromDatabase(ctx, userID, businessID)
		if err != nil {
			return nil, false, err
		}
		if workspace == nil {
			return nil, false, nil
		}
		return workspace, true, nil
	}
	if service.cache == nil {
		workspace, _, err := load(ctx)
		return workspace, err
	}
	return cache.Load(ctx, service.cache, cache.MembershipKey(businessID, userID),
		func(*access.WorkspaceAccess) time.Duration { return cache.MembershipTTL }, load)
}

func (service *Service) resolveWorkspaceFromDatabase(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*access.WorkspaceAccess, error) {
	business, member, err := service.repository.WorkspaceMembership(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace access: %w", err)
	}
	if business == nil || member == nil {
		return nil, nil
	}
	var extras []string
	if len(member.Permissions) > 0 {
		_ = json.Unmarshal(member.Permissions, &extras)
	}
	effective := access.Effective(member.Role, extras)
	permissions := make([]string, len(effective))
	for index, permission := range effective {
		permissions[index] = string(permission)
	}
	return &access.WorkspaceAccess{
		MembershipID: member.ID, UserID: member.UserID, BusinessID: member.BusinessID,
		Role: member.Role, Status: member.Status, BusinessStatus: business.Status,
		Permissions: permissions, JoinedAt: member.JoinedAt,
	}, nil
}

// InvalidateMembership drops the cached membership and permissions for one
// business user pair. Staff service calls it after every membership change.
func (service *Service) InvalidateMembership(ctx context.Context, businessID, userID uuid.UUID) {
	if service.cache == nil {
		return
	}
	service.cache.Delete(ctx, cache.MembershipKey(businessID, userID))
}

func activeWorkspace(workspace *access.WorkspaceAccess) bool {
	return workspace != nil &&
		workspace.BusinessStatus == models.BusinessStatusActive &&
		workspace.Status == models.MembershipStatusActive &&
		workspace.JoinedAt != nil
}

func (service *Service) CanUse(
	ctx context.Context,
	userID, businessID uuid.UUID,
	permission string,
) (bool, error) {
	workspace, err := service.ResolveWorkspace(ctx, userID, businessID)
	if err != nil {
		return false, err
	}
	if workspace == nil || permission == "" {
		return workspace != nil, nil
	}
	return workspace.Has(access.Permission(permission)), nil
}

func (service *Service) CanManage(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	workspace, err := service.ResolveWorkspace(ctx, userID, businessID)
	if err != nil {
		return false, fmt.Errorf("authorize business admin access: %w", err)
	}
	if !activeWorkspace(workspace) {
		return false, nil
	}
	return workspace.Role == models.BusinessRoleOwner || workspace.Role == models.BusinessRoleAdmin, nil
}

func (service *Service) GetForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*models.Business, error) {
	allowed, err := service.CanAccess(ctx, userID, businessID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apperrors.NotFound(fmt.Errorf("business not found"))
	}
	business, err := service.repository.ByIDForUser(ctx, userID, businessID)
	if err != nil {
		return nil, err
	}
	return business, nil
}

func (service *Service) ListForUser(ctx context.Context, userID uuid.UUID) ([]models.Business, error) {
	businesses, err := service.repository.ListForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list businesses for user: %w", err)
	}
	return businesses, nil
}

func (service *Service) UpdateForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
	input UpdateInput,
) (*models.Business, error) {
	allowed, err := service.CanUse(ctx, userID, businessID, string(access.BusinessSettings))
	if err != nil {
		return nil, fmt.Errorf("authorize business update: %w", err)
	}
	if !allowed {
		return nil, apperrors.Forbidden(fmt.Errorf("business settings permission required"))
	}
	updates := make(map[string]any)
	if input.Name != nil {
		updates["name"] = strings.TrimSpace(*input.Name)
	}
	if input.Description != nil {
		updates["description"] = strings.TrimSpace(*input.Description)
	}
	if input.BusinessType != nil {
		updates["business_type"] = strings.TrimSpace(*input.BusinessType)
	}
	if input.Country != nil {
		updates["country"] = strings.ToUpper(strings.TrimSpace(*input.Country))
	}
	if input.Currency != nil {
		updates["currency"] = strings.ToUpper(strings.TrimSpace(*input.Currency))
	}
	if input.Metadata != nil {
		updates["metadata"] = models.JSONB(*input.Metadata)
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one business field must be provided"))
	}
	business, err := service.repository.UpdateBusiness(ctx, businessID, updates)
	if err != nil {
		return nil, fmt.Errorf("update business: %w", err)
	}
	return business, nil
}

// DeletionRecoveryPeriod is the time a workspace owner has to cancel a
// voluntary workspace deletion before the final deletion runs.
const DeletionRecoveryPeriod = 7 * 24 * time.Hour

// ExportLinkTTL is how long a completed workspace export download link stays
// valid before the file is removed.
const ExportLinkTTL = 24 * time.Hour

const maxMediaCleanupAttempts = 8

func (service *Service) recordEvent(
	ctx context.Context,
	businessID *uuid.UUID,
	actorUserID *uuid.UUID,
	actorType, eventType, targetType, targetID string,
	metadata map[string]any,
) {
	if metadata == nil {
		metadata = map[string]any{}
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		encoded = []byte(`{}`)
	}
	_ = service.repository.RecordLifecycleEvent(ctx, &models.DataLifecycleEvent{
		BusinessID: businessID, ActorUserID: actorUserID, ActorType: actorType,
		EventType: eventType, TargetType: targetType, TargetID: targetID,
		Metadata: models.JSONB(encoded), CreatedAt: service.now(),
	})
}

// RequestDeletionForUser starts the seven-day recovery window. Only the
// workspace owner can request it, and the owner must type the exact workspace
// name. Normal access stops immediately because membership and workspace
// queries require an active business. Connected channels are disabled and
// other members' sessions are revoked in the same database transaction.
func (service *Service) RequestDeletionForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
	confirmName string,
) (*models.Business, error) {
	business, member, err := service.repository.WorkspaceMembership(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("load workspace for deletion: %w", err)
	}
	if business == nil || member == nil {
		return nil, apperrors.NotFound(fmt.Errorf("workspace not found"))
	}
	if member.Role != models.BusinessRoleOwner || member.Status != models.MembershipStatusActive || member.JoinedAt == nil {
		return nil, apperrors.Forbidden(fmt.Errorf("only the workspace owner can delete the workspace"))
	}
	if strings.TrimSpace(confirmName) != business.Name {
		return nil, apperrors.Invalid(fmt.Errorf("type the exact workspace name to confirm deletion"))
	}
	if business.Status == models.BusinessStatusPendingDeletion {
		return business, nil
	}
	if business.Status != models.BusinessStatusActive {
		return nil, apperrors.Invalid(fmt.Errorf("workspace is not active"))
	}
	now := service.now().UTC()
	scheduledFor := now.Add(DeletionRecoveryPeriod)
	updated, err := service.repository.BeginDeletion(ctx, businessID, userID, now, scheduledFor)
	if err != nil {
		return nil, err
	}
	service.invalidateMemberships(ctx, businessID)
	return updated, nil
}

// PendingDeletionsForOwner lists workspaces in the recovery window that this
// owner can still restore.
func (service *Service) PendingDeletionsForOwner(ctx context.Context, userID uuid.UUID) ([]models.Business, error) {
	return service.repository.ListPendingDeletionsForOwner(ctx, userID, 50)
}

// CancelDeletionForUser restores a workspace while the recovery window is open.
// The database transition enforces the deadline, so a concurrent request or
// late cancel cannot restore a workspace after its window ends.
func (service *Service) CancelDeletionForUser(ctx context.Context, userID, businessID uuid.UUID) (*models.Business, error) {
	business, member, err := service.repository.WorkspaceMembership(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("load workspace for recovery: %w", err)
	}
	if business == nil || member == nil {
		return nil, apperrors.NotFound(fmt.Errorf("workspace not found"))
	}
	if member.Role != models.BusinessRoleOwner || member.Status != models.MembershipStatusActive || member.JoinedAt == nil {
		return nil, apperrors.Forbidden(fmt.Errorf("only the workspace owner can cancel deletion"))
	}
	if business.Status != models.BusinessStatusPendingDeletion {
		return nil, apperrors.Invalid(fmt.Errorf("workspace is not pending deletion"))
	}
	now := service.now().UTC()
	if business.DeletionScheduledFor != nil && !now.Before(*business.DeletionScheduledFor) {
		return nil, apperrors.Conflict(fmt.Errorf("the recovery period has ended"))
	}
	updated, err := service.repository.RestoreDeletion(ctx, businessID, now)
	if err != nil {
		return nil, err
	}
	service.invalidateMemberships(ctx, businessID)
	return updated, nil
}

// ExportForUser returns the synchronous JSON export for an owner or admin.
// The user-facing flow uses the asynchronous ZIP export endpoints instead.
func (service *Service) ExportForUser(ctx context.Context, userID, businessID uuid.UUID) (map[string]any, error) {
	allowed, err := service.repository.CanManage(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("authorize workspace export: %w", err)
	}
	if !allowed {
		return nil, apperrors.Forbidden(fmt.Errorf("workspace owner or admin role required"))
	}
	return service.repository.ExportBusinessData(ctx, businessID)
}

// FinalizeDueDeletions runs the final deletion for workspaces whose recovery
// window ended. It is idempotent: once a workspace is closed it is no longer
// returned by DueForDeletion. A failure leaves the workspace pending so the
// next pass retries it, and records a purge_failed audit event.
func (service *Service) FinalizeDueDeletions(ctx context.Context, now time.Time, limit int) (int, error) {
	due, err := service.repository.DueForDeletion(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	finalized := 0
	var firstErr error
	for i := range due {
		business := due[i]
		service.recordEvent(ctx, &business.ID, nil, "system", "purge_started", "business", business.ID.String(), map[string]any{
			"scheduled_for": formatOptionalTime(business.DeletionScheduledFor),
		})
		if err := service.repository.FinalizeBusinessDeletion(ctx, business.ID, now); err != nil {
			service.recordEvent(ctx, &business.ID, nil, "system", "purge_failed", "business", business.ID.String(), map[string]any{
				"retry_scheduled": true,
				"attempt_at":      now.UTC().Format(time.RFC3339),
			})
			if firstErr == nil {
				firstErr = fmt.Errorf("finalize workspace %s: %w", business.ID, err)
			}
			continue
		}
		service.recordEvent(ctx, &business.ID, nil, "system", "purge_completed", "business", business.ID.String(), map[string]any{
			"completed_at": now.UTC().Format(time.RFC3339),
		})
		service.invalidateMemberships(ctx, business.ID)
		finalized++
	}
	if _, cleanupErr := service.ProcessMediaCleanupJobs(ctx, now, 20); cleanupErr != nil && firstErr == nil {
		firstErr = cleanupErr
	}
	return finalized, firstErr
}

func formatOptionalTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

// ProcessMediaCleanupJobs removes external media objects queued by workspace
// purge or customer deletion. Failed jobs are retried with backoff and become
// terminal failed after maxMediaCleanupAttempts.
func (service *Service) ProcessMediaCleanupJobs(ctx context.Context, now time.Time, limit int) (int, error) {
	jobs, err := service.repository.DueCleanupJobs(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	completed := 0
	var firstErr error
	for i := range jobs {
		job := jobs[i]
		var urls []string
		if err := json.Unmarshal(job.URLs, &urls); err != nil {
			urls = nil
		}
		var failure error
		for _, url := range urls {
			if err := service.deleteMediaURL(ctx, url); err != nil {
				failure = err
				break
			}
		}
		eventTarget := ""
		if job.BusinessID != nil {
			eventTarget = job.BusinessID.String()
		}
		if failure == nil {
			if err := service.repository.CompleteCleanupJob(ctx, job.ID, now); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			service.recordEvent(ctx, job.BusinessID, nil, "system", "media_cleanup_completed", "media_job", job.ID.String(), map[string]any{
				"files": len(urls),
			})
			completed++
			continue
		}
		attempts := job.Attempts + 1
		message := truncateText(failure.Error(), 300)
		if attempts >= maxMediaCleanupAttempts {
			_ = service.repository.FailCleanupJob(ctx, job.ID, attempts, message, now)
			service.recordEvent(ctx, job.BusinessID, nil, "system", "media_cleanup_failed", "media_job", job.ID.String(), map[string]any{
				"attempts": attempts, "final": true, "target": eventTarget,
			})
		} else {
			backoff := time.Duration(1<<min(attempts, 6)) * time.Minute
			next := now.Add(backoff)
			_ = service.repository.RetryCleanupJob(ctx, job.ID, attempts, message, next, now)
			service.recordEvent(ctx, job.BusinessID, nil, "system", "purge_failed", "media_job", job.ID.String(), map[string]any{
				"attempts": attempts, "retry_scheduled": true, "next_attempt_at": next.UTC().Format(time.RFC3339),
			})
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("media cleanup job %s: %w", job.ID, failure)
		}
	}
	return completed, firstErr
}

func (service *Service) deleteMediaURL(ctx context.Context, url string) error {
	if len(service.mediaDeleters) == 0 {
		return fmt.Errorf("no media deleter is configured")
	}
	var lastErr error
	for _, deleter := range service.mediaDeleters {
		if err := deleter.Delete(ctx, url); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("media deletion failed")
	}
	return lastErr
}

func truncateText(value string, maxLength int) string {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) <= maxLength {
		return trimmed
	}
	return trimmed[:maxLength]
}

// StartDeletionFinalizer runs the due-deletion pass, export worker and media
// cleanup retries in the background.
func (service *Service) StartDeletionFinalizer(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := service.now().UTC()
				_, _ = service.FinalizeDueDeletions(ctx, now, 50)
				_, _ = service.ProcessPendingExports(ctx, now)
				_, _ = service.ProcessMediaCleanupJobs(ctx, now, 20)
			}
		}
	}()
}

// invalidateMemberships drops cached membership lookups so access changes take
// effect immediately.
func (service *Service) invalidateMemberships(ctx context.Context, businessID uuid.UUID) {
	if service.cache == nil {
		return
	}
	if members, err := service.repository.MemberUserIDs(ctx, businessID); err == nil {
		for _, memberID := range members {
			service.cache.Delete(ctx, cache.MembershipKey(businessID, memberID))
		}
	}
}

func (service *Service) DeleteForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
) error {
	allowed, err := service.repository.CanManage(ctx, userID, businessID)
	if err != nil {
		return fmt.Errorf("authorize business deletion: %w", err)
	}
	if !allowed {
		return apperrors.Forbidden(fmt.Errorf("business owner or admin role required"))
	}
	if err := service.repository.DeleteBusiness(ctx, businessID); err != nil {
		return fmt.Errorf("delete business: %w", err)
	}
	if service.cache != nil {
		if members, err := service.repository.MemberUserIDs(ctx, businessID); err == nil {
			for _, memberID := range members {
				service.cache.Delete(ctx, cache.MembershipKey(businessID, memberID))
			}
		}
	}
	return nil
}

type UpdateInput struct {
	Name         *string
	Description  *string
	BusinessType *string
	Country      *string
	Currency     *string
	Metadata     *[]byte
}

type CreateInput struct {
	Name         string
	Description  string
	BusinessType string
	Country      string
	Currency     string
	Metadata     models.JSONB
}

func (service *Service) CreateForUser(
	ctx context.Context,
	userID uuid.UUID,
	input CreateInput,
) (*models.Business, error) {
	business := &models.Business{
		Name:         strings.TrimSpace(input.Name),
		Description:  strings.TrimSpace(input.Description),
		BusinessType: strings.TrimSpace(input.BusinessType),
		Country:      strings.ToUpper(strings.TrimSpace(input.Country)),
		Currency:     strings.ToUpper(strings.TrimSpace(input.Currency)),
		Metadata:     input.Metadata,
		Status:       models.BusinessStatusActive,
	}
	if len(business.Metadata) == 0 {
		business.Metadata = models.JSONB(`{}`)
	}
	if business.Name == "" || len(business.Name) > 200 ||
		len(business.Description) > 2000 ||
		business.BusinessType == "" || len(business.BusinessType) > 100 {
		return nil, apperrors.Invalid(fmt.Errorf("business name and type are required"))
	}
	if len(business.Country) != 2 || len(business.Currency) != 3 {
		return nil, apperrors.Invalid(fmt.Errorf("country must be an ISO 3166-1 alpha-2 code and currency an ISO 4217 code"))
	}
	for _, character := range business.Country + business.Currency {
		if character < 'A' || character > 'Z' {
			return nil, apperrors.Invalid(fmt.Errorf("country and currency codes must contain uppercase ASCII letters"))
		}
	}
	allowance, err := service.WorkspaceAllowance(ctx, userID)
	if err != nil {
		return nil, err
	}
	// The first workspace is created during onboarding, before a plan is
	// selected. Every additional workspace requires a live account plan with
	// spare capacity.
	if allowance.Owned > 0 {
		if !allowance.Subscribed {
			return nil, apperrors.Conflict(fmt.Errorf("choose a subscription plan before creating another workspace"))
		}
		if allowance.Limit > 0 && allowance.Owned >= int64(allowance.Limit) {
			return nil, apperrors.Conflict(fmt.Errorf("your %s plan includes %d workspace%s; upgrade your plan to add another", allowance.PlanName, allowance.Limit, map[bool]string{true: "", false: "s"}[allowance.Limit == 1]))
		}
	}
	if err := service.repository.CreateOwned(ctx, userID, business); err != nil {
		return nil, fmt.Errorf("create business: %w", err)
	}
	return business, nil
}
