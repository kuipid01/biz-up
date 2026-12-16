package service

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type fakeDeletionRepository struct {
	mu                     sync.Mutex
	businesses             map[uuid.UUID]*models.Business
	members                map[uuid.UUID]map[uuid.UUID]*models.BusinessMember
	events                 []models.DataLifecycleEvent
	exports                map[uuid.UUID]*models.WorkspaceExport
	exportData             map[uuid.UUID]map[string][]map[string]any
	cleanupJobs            map[uuid.UUID]*models.MediaCleanupJob
	finalized              []uuid.UUID
	purgeFailuresRemaining int
}

func newFakeDeletionRepo() *fakeDeletionRepository {
	return &fakeDeletionRepository{
		businesses:  map[uuid.UUID]*models.Business{},
		members:     map[uuid.UUID]map[uuid.UUID]*models.BusinessMember{},
		exports:     map[uuid.UUID]*models.WorkspaceExport{},
		exportData:  map[uuid.UUID]map[string][]map[string]any{},
		cleanupJobs: map[uuid.UUID]*models.MediaCleanupJob{},
	}
}

func (f *fakeDeletionRepository) addBusiness(business *models.Business, ownerID uuid.UUID, role models.BusinessRole) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.businesses == nil {
		f.businesses = map[uuid.UUID]*models.Business{}
	}
	if f.members == nil {
		f.members = map[uuid.UUID]map[uuid.UUID]*models.BusinessMember{}
	}
	f.businesses[business.ID] = business
	if f.members[business.ID] == nil {
		f.members[business.ID] = map[uuid.UUID]*models.BusinessMember{}
	}
	joined := time.Now().UTC().Add(-time.Hour)
	f.members[business.ID][ownerID] = &models.BusinessMember{
		UserID: ownerID, BusinessID: business.ID, Role: role,
		Status: models.MembershipStatusActive, JoinedAt: &joined,
	}
}

func (f *fakeDeletionRepository) addMember(businessID, userID uuid.UUID, role models.BusinessRole) {
	f.mu.Lock()
	defer f.mu.Unlock()
	joined := time.Now().UTC().Add(-time.Hour)
	f.members[businessID][userID] = &models.BusinessMember{
		UserID: userID, BusinessID: businessID, Role: role,
		Status: models.MembershipStatusActive, JoinedAt: &joined,
	}
}

func (f *fakeDeletionRepository) ActiveMembership(ctx context.Context, userID, businessID uuid.UUID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	member := f.memberLocked(businessID, userID)
	return business != nil && business.Status == models.BusinessStatusActive &&
		member != nil && member.Status == models.MembershipStatusActive && member.JoinedAt != nil, nil
}

func (f *fakeDeletionRepository) memberLocked(businessID, userID uuid.UUID) *models.BusinessMember {
	if rows, ok := f.members[businessID]; ok {
		return rows[userID]
	}
	return nil
}

func (f *fakeDeletionRepository) WorkspaceMembership(ctx context.Context, userID, businessID uuid.UUID) (*models.Business, *models.BusinessMember, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	member := f.memberLocked(businessID, userID)
	if business == nil {
		return nil, nil, nil
	}
	var copyMember models.BusinessMember
	if member != nil {
		copyMember = *member
		member = &copyMember
	}
	businessCopy := *business
	return &businessCopy, member, nil
}

func (f *fakeDeletionRepository) CanManage(ctx context.Context, userID, businessID uuid.UUID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	member := f.memberLocked(businessID, userID)
	if business == nil || member == nil || business.Status != models.BusinessStatusActive ||
		member.Status != models.MembershipStatusActive || member.JoinedAt == nil {
		return false, nil
	}
	return member.Role == models.BusinessRoleOwner || member.Role == models.BusinessRoleAdmin, nil
}

func (f *fakeDeletionRepository) ByIDForUser(ctx context.Context, userID, businessID uuid.UUID) (*models.Business, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	if business != nil {
		copyBusiness := *business
		return &copyBusiness, nil
	}
	return nil, apperrors.NotFound(nil)
}

func (f *fakeDeletionRepository) ListForUser(ctx context.Context, userID uuid.UUID) ([]models.Business, error) {
	return nil, nil
}

func (f *fakeDeletionRepository) CreateOwned(ctx context.Context, userID uuid.UUID, business *models.Business) error {
	return nil
}

func (f *fakeDeletionRepository) CountOwned(ctx context.Context, userID uuid.UUID) (int64, error) {
	return 1, nil
}

func (f *fakeDeletionRepository) UpdateBusiness(ctx context.Context, businessID uuid.UUID, updates map[string]any) (*models.Business, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	if business == nil {
		return nil, apperrors.NotFound(nil)
	}
	for key, value := range updates {
		switch key {
		case "status":
			business.Status = value.(models.BusinessStatus)
		case "deletion_requested_at":
			if value == nil {
				business.DeletionRequestedAt = nil
			} else {
				v := value.(time.Time)
				business.DeletionRequestedAt = &v
			}
		case "deletion_scheduled_for":
			if value == nil {
				business.DeletionScheduledFor = nil
			} else {
				v := value.(time.Time)
				business.DeletionScheduledFor = &v
			}
		case "deletion_requested_by":
			if value == nil {
				business.DeletionRequestedBy = nil
			} else {
				v := value.(uuid.UUID)
				business.DeletionRequestedBy = &v
			}
		}
	}
	copyBusiness := *business
	return &copyBusiness, nil
}

func (f *fakeDeletionRepository) DeleteBusiness(ctx context.Context, businessID uuid.UUID) error {
	return nil
}

func (f *fakeDeletionRepository) ListPendingDeletionsForOwner(ctx context.Context, userID uuid.UUID, limit int) ([]models.Business, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.Business
	for businessID, business := range f.businesses {
		member := f.memberLocked(businessID, userID)
		if business.Status == models.BusinessStatusPendingDeletion && member != nil && member.Role == models.BusinessRoleOwner {
			out = append(out, *business)
		}
	}
	return out, nil
}

func (f *fakeDeletionRepository) DueForDeletion(ctx context.Context, now time.Time, limit int) ([]models.Business, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.Business
	for _, business := range f.businesses {
		if business.Status == models.BusinessStatusPendingDeletion &&
			business.DeletionScheduledFor != nil && !now.Before(*business.DeletionScheduledFor) {
			out = append(out, *business)
		}
	}
	return out, nil
}

func (f *fakeDeletionRepository) BeginDeletion(
	ctx context.Context,
	businessID, requestedBy uuid.UUID,
	now, scheduledFor time.Time,
) (*models.Business, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	if business == nil || business.Status != models.BusinessStatusActive {
		return nil, apperrors.Conflict(errors.New("workspace is not active"))
	}
	business.Status = models.BusinessStatusPendingDeletion
	business.DeletionRequestedAt = &now
	business.DeletionScheduledFor = &scheduledFor
	business.DeletionRequestedBy = &requestedBy
	f.events = append(f.events, models.DataLifecycleEvent{
		BusinessID: &businessID, ActorUserID: &requestedBy, ActorType: "owner",
		EventType: "deletion_requested", TargetType: "business", TargetID: businessID.String(),
		CreatedAt: now,
	})
	copyBusiness := *business
	return &copyBusiness, nil
}

func (f *fakeDeletionRepository) RestoreDeletion(ctx context.Context, businessID uuid.UUID, now time.Time) (*models.Business, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	if business == nil {
		return nil, apperrors.NotFound(errors.New("workspace not found"))
	}
	if business.Status != models.BusinessStatusPendingDeletion {
		return nil, apperrors.Invalid(errors.New("workspace is not pending deletion"))
	}
	if business.DeletionScheduledFor == nil || !now.Before(*business.DeletionScheduledFor) {
		return nil, apperrors.Conflict(errors.New("the recovery period has ended"))
	}
	business.Status = models.BusinessStatusActive
	business.DeletionRequestedAt = nil
	business.DeletionScheduledFor = nil
	business.DeletionRequestedBy = nil
	for _, eventType := range []string{"recovery_requested", "deletion_cancelled"} {
		f.events = append(f.events, models.DataLifecycleEvent{
			BusinessID: &businessID, ActorType: "owner", EventType: eventType,
			TargetType: "business", TargetID: businessID.String(), CreatedAt: now,
		})
	}
	copyBusiness := *business
	return &copyBusiness, nil
}

func (f *fakeDeletionRepository) RecordLifecycleEvent(ctx context.Context, event *models.DataLifecycleEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if event.ID == uuid.Nil {
		event.ID = uuid.New()
	}
	f.events = append(f.events, *event)
	return nil
}

func (f *fakeDeletionRepository) eventsOfType(eventType string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, event := range f.events {
		if event.EventType == eventType {
			count++
		}
	}
	return count
}

func (f *fakeDeletionRepository) FinalizeBusinessDeletion(ctx context.Context, businessID uuid.UUID, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	business := f.businesses[businessID]
	if business == nil || business.Status != models.BusinessStatusPendingDeletion {
		return nil
	}
	if f.purgeFailuresRemaining > 0 {
		f.purgeFailuresRemaining--
		return errors.New("simulated purge failure")
	}
	business.Status = models.BusinessStatusClosed
	f.finalized = append(f.finalized, businessID)
	return nil
}

func (f *fakeDeletionRepository) ExportBusinessData(ctx context.Context, businessID uuid.UUID) (map[string]any, error) {
	return map[string]any{"business": map[string]any{"id": businessID.String()}}, nil
}

func (f *fakeDeletionRepository) AddMember(ctx context.Context, member *models.BusinessMember) error {
	return nil
}

func (f *fakeDeletionRepository) MemberUserIDs(ctx context.Context, businessID uuid.UUID) ([]uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]uuid.UUID, 0)
	for userID := range f.members[businessID] {
		ids = append(ids, userID)
	}
	return ids, nil
}

func (f *fakeDeletionRepository) ExportTables(ctx context.Context, businessID uuid.UUID) (map[string][]map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if data, ok := f.exportData[businessID]; ok {
		return data, nil
	}
	return map[string][]map[string]any{}, nil
}

func (f *fakeDeletionRepository) CreateExport(ctx context.Context, export *models.WorkspaceExport) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	copyExport := *export
	f.exports[export.ID] = &copyExport
	return nil
}

func (f *fakeDeletionRepository) ExportByID(ctx context.Context, businessID, exportID uuid.UUID) (*models.WorkspaceExport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	export := f.exports[exportID]
	if export == nil || export.BusinessID != businessID {
		return nil, nil
	}
	copyExport := *export
	return &copyExport, nil
}

func (f *fakeDeletionRepository) PendingExports(ctx context.Context, now time.Time, limit int) ([]models.WorkspaceExport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.WorkspaceExport
	for _, export := range f.exports {
		if export.Status == "pending" {
			out = append(out, *export)
		}
	}
	return out, nil
}

func (f *fakeDeletionRepository) ClaimExport(ctx context.Context, exportID uuid.UUID, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	export := f.exports[exportID]
	if export == nil || export.Status != "pending" {
		return false, nil
	}
	export.Status = "processing"
	export.UpdatedAt = now
	return true, nil
}

func (f *fakeDeletionRepository) CompleteExport(ctx context.Context, exportID uuid.UUID, filePath string, fileSize int64, now, expiresAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	export := f.exports[exportID]
	if export == nil {
		return errors.New("export missing")
	}
	export.Status = "completed"
	export.FilePath = filePath
	export.FileSize = fileSize
	export.CompletedAt = &now
	export.ExpiresAt = &expiresAt
	export.UpdatedAt = now
	return nil
}

func (f *fakeDeletionRepository) FailExport(ctx context.Context, exportID uuid.UUID, message string, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if export := f.exports[exportID]; export != nil {
		export.Status = "failed"
		export.Error = message
		export.UpdatedAt = now
	}
	return nil
}

func (f *fakeDeletionRepository) MarkExportExpired(ctx context.Context, exportID uuid.UUID, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if export := f.exports[exportID]; export != nil {
		export.Status = "expired"
		export.UpdatedAt = now
	}
	return nil
}

func (f *fakeDeletionRepository) RecordExportDownload(ctx context.Context, exportID uuid.UUID, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if export := f.exports[exportID]; export != nil {
		export.DownloadedAt = &now
	}
	return nil
}

func (f *fakeDeletionRepository) ExpireExports(ctx context.Context, now time.Time) ([]models.WorkspaceExport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var expired []models.WorkspaceExport
	for _, export := range f.exports {
		if export.Status == "completed" && export.ExpiresAt != nil && !now.Before(*export.ExpiresAt) {
			export.Status = "expired"
			export.UpdatedAt = now
			expired = append(expired, *export)
		}
	}
	return expired, nil
}

func (f *fakeDeletionRepository) DueCleanupJobs(ctx context.Context, now time.Time, limit int) ([]models.MediaCleanupJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.MediaCleanupJob
	for _, job := range f.cleanupJobs {
		if job.Status == "pending" && !now.Before(job.NextAttemptAt) {
			out = append(out, *job)
		}
	}
	return out, nil
}

func (f *fakeDeletionRepository) CompleteCleanupJob(ctx context.Context, jobID uuid.UUID, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if job := f.cleanupJobs[jobID]; job != nil {
		job.Status = "completed"
		job.LastError = ""
		job.UpdatedAt = now
	}
	return nil
}

func (f *fakeDeletionRepository) RetryCleanupJob(ctx context.Context, jobID uuid.UUID, attempts int, message string, nextAttempt time.Time, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if job := f.cleanupJobs[jobID]; job != nil {
		job.Status = "pending"
		job.Attempts = attempts
		job.LastError = message
		job.NextAttemptAt = nextAttempt
		job.UpdatedAt = now
	}
	return nil
}

func (f *fakeDeletionRepository) FailCleanupJob(ctx context.Context, jobID uuid.UUID, attempts int, message string, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if job := f.cleanupJobs[jobID]; job != nil {
		job.Status = "failed"
		job.Attempts = attempts
		job.LastError = message
		job.UpdatedAt = now
	}
	return nil
}

func newDeletionFixture() (*fakeDeletionRepository, *Service, uuid.UUID, uuid.UUID) {
	ownerID := uuid.New()
	businessID := uuid.New()
	repo := newFakeDeletionRepo()
	repo.addBusiness(&models.Business{
		ID: businessID, Name: "Test Shop", Country: "NG", Currency: "NGN",
		Status: models.BusinessStatusActive,
	}, ownerID, models.BusinessRoleOwner)
	svc := New(repo)
	svc.SetExportDirectory(filepath.Join(os.TempDir(), "biztika-test-exports-"+uuid.NewString()))
	return repo, svc, ownerID, businessID
}

func TestRequestDeletionRequiresOwnerAndExactName(t *testing.T) {
	repo, svc, ownerID, businessID := newDeletionFixture()
	ctx := context.Background()
	staffID := uuid.New()
	repo.addMember(businessID, staffID, models.BusinessRoleManager)

	if _, err := svc.RequestDeletionForUser(ctx, staffID, businessID, "Test Shop"); apperrors.KindOf(err) != apperrors.KindForbidden {
		t.Fatalf("non-owner deletion error = %v, want forbidden", err)
	}
	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID, "Wrong Name"); apperrors.KindOf(err) != apperrors.KindInvalid {
		t.Fatalf("wrong confirm name error = %v, want invalid", err)
	}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })

	business, err := svc.RequestDeletionForUser(ctx, ownerID, businessID, "Test Shop")
	if err != nil {
		t.Fatalf("owner deletion request failed: %v", err)
	}
	if business.Status != models.BusinessStatusPendingDeletion {
		t.Fatalf("status = %q, want pending_deletion", business.Status)
	}
	if business.DeletionRequestedAt == nil || !business.DeletionRequestedAt.Equal(now) {
		t.Fatalf("deletion_requested_at = %v, want %v", business.DeletionRequestedAt, now)
	}
	if business.DeletionScheduledFor == nil || !business.DeletionScheduledFor.Equal(now.Add(7*24*time.Hour)) {
		t.Fatalf("deletion_scheduled_for = %v, want now+7d", business.DeletionScheduledFor)
	}
	if repo.eventsOfType("deletion_requested") != 1 {
		t.Fatalf("expected one deletion_requested event, got %d", repo.eventsOfType("deletion_requested"))
	}
	allowed, err := svc.CanAccess(ctx, ownerID, businessID)
	if err != nil || allowed {
		t.Fatalf("pending-deletion workspace access allowed = %v, err = %v; want false", allowed, err)
	}

	// A second request from the owner is idempotent and keeps the same schedule.
	again, err := svc.RequestDeletionForUser(ctx, ownerID, businessID, "Test Shop")
	if err != nil {
		t.Fatalf("repeat deletion request failed: %v", err)
	}
	if again.DeletionScheduledFor == nil || !again.DeletionScheduledFor.Equal(*business.DeletionScheduledFor) {
		t.Fatalf("repeat request changed schedule: %v vs %v", again.DeletionScheduledFor, business.DeletionScheduledFor)
	}
	if repo.eventsOfType("deletion_requested") != 1 {
		t.Fatal("repeat request wrote a second deletion_requested event")
	}
}

func TestRecoveryWindowEnforcedWithClock(t *testing.T) {
	repo, svc, ownerID, businessID := newDeletionFixture()
	ctx := context.Background()
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	now := start
	svc.SetClock(func() time.Time { return now })

	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID, "Test Shop"); err != nil {
		t.Fatalf("request deletion: %v", err)
	}

	// Unauthorized member cannot restore the workspace.
	staffID := uuid.New()
	repo.addMember(businessID, staffID, models.BusinessRoleAdmin)
	if _, err := svc.CancelDeletionForUser(ctx, staffID, businessID); apperrors.KindOf(err) != apperrors.KindForbidden {
		t.Fatalf("non-owner recovery error = %v, want forbidden", err)
	}

	// Recovery after 6 days works and records audit events.
	now = start.Add(6 * 24 * time.Hour)
	restored, err := svc.CancelDeletionForUser(ctx, ownerID, businessID)
	if err != nil {
		t.Fatalf("recovery inside window failed: %v", err)
	}
	if restored.Status != models.BusinessStatusActive {
		t.Fatalf("restored status = %q, want active", restored.Status)
	}
	if repo.eventsOfType("recovery_requested") != 1 || repo.eventsOfType("deletion_cancelled") != 1 {
		t.Fatal("recovery audit events were not recorded")
	}

	// A workspace whose window expired cannot be recovered.
	now = start.Add(8 * 24 * time.Hour)
	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID, "Test Shop"); err != nil {
		t.Fatalf("second deletion request: %v", err)
	}
	now = now.Add(7*24*time.Hour + time.Second)
	if _, err := svc.CancelDeletionForUser(ctx, ownerID, businessID); apperrors.KindOf(err) != apperrors.KindConflict {
		t.Fatalf("expired recovery error = %v, want conflict", err)
	}
}

func TestConcurrentRecoveryOnlySucceedsOnce(t *testing.T) {
	_, svc, ownerID, businessID := newDeletionFixture()
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })
	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID, "Test Shop"); err != nil {
		t.Fatalf("request deletion: %v", err)
	}

	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, results[index] = svc.CancelDeletionForUser(ctx, ownerID, businessID)
		}(i)
	}
	wg.Wait()
	successes := 0
	for _, err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent recovery successes = %d, want 1 (errors: %v)", successes, results)
	}
}

func TestPermanentPurgeRetryAndAudit(t *testing.T) {
	repo, svc, ownerID, businessID := newDeletionFixture()
	ctx := context.Background()
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return start })
	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID, "Test Shop"); err != nil {
		t.Fatalf("request deletion: %v", err)
	}

	due := start.Add(7 * 24 * time.Hour)
	repo.purgeFailuresRemaining = 1
	count, err := svc.FinalizeDueDeletions(ctx, due, 10)
	if err == nil || count != 0 {
		t.Fatalf("failed purge count = %d, err = %v; want 0 and error", count, err)
	}
	if repo.eventsOfType("purge_started") != 1 || repo.eventsOfType("purge_failed") != 1 {
		t.Fatal("failed purge audit events missing")
	}
	if repo.businesses[businessID].Status != models.BusinessStatusPendingDeletion {
		t.Fatal("failed purge must leave workspace pending for retry")
	}

	count, err = svc.FinalizeDueDeletions(ctx, due, 10)
	if err != nil || count != 1 {
		t.Fatalf("retry purge count = %d, err = %v; want 1 and nil", count, err)
	}
	if repo.eventsOfType("purge_completed") != 1 {
		t.Fatal("purge_completed audit event missing")
	}
	if repo.businesses[businessID].Status != models.BusinessStatusClosed {
		t.Fatalf("status after purge = %q, want closed", repo.businesses[businessID].Status)
	}

	// Second pass is idempotent.
	count, err = svc.FinalizeDueDeletions(ctx, due.Add(time.Hour), 10)
	if err != nil || count != 0 {
		t.Fatalf("idempotent purge count = %d, err = %v; want 0 and nil", count, err)
	}
}

func TestAsyncExportZipIsIsolatedAndExpires(t *testing.T) {
	repo, svc, ownerA, businessA := newDeletionFixture()
	ctx := context.Background()
	ownerB := uuid.New()
	businessB := uuid.New()
	repo.addBusiness(&models.Business{ID: businessB, Name: "Other Shop", Status: models.BusinessStatusActive}, ownerB, models.BusinessRoleOwner)
	managerID := uuid.New()
	repo.addMember(businessA, managerID, models.BusinessRoleManager)
	repo.exportData[businessA] = map[string][]map[string]any{
		"customers":     {{"id": "cust-a", "first_name": "Ada", "phone": "+2348000000001"}},
		"orders":        {{"id": "order-a", "total": int64(500000), "currency": "NGN"}},
		"conversations": {{"id": "conv-a", "customer_id": "cust-a"}},
	}
	repo.exportData[businessB] = map[string][]map[string]any{
		"customers": {{"id": "cust-b", "first_name": "Other Tenant"}},
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })

	// Manager is not authorized to export; another tenant's owner cannot export A.
	if _, err := svc.RequestExport(ctx, managerID, businessA); apperrors.KindOf(err) != apperrors.KindForbidden {
		t.Fatalf("manager export error = %v, want forbidden", err)
	}
	if _, err := svc.RequestExport(ctx, ownerB, businessA); apperrors.KindOf(err) != apperrors.KindForbidden {
		t.Fatalf("cross-tenant export error = %v, want forbidden", err)
	}

	export, err := svc.RequestExport(ctx, ownerA, businessA)
	if err != nil {
		t.Fatalf("request export: %v", err)
	}
	if repo.eventsOfType("export_requested") != 1 {
		t.Fatal("export_requested audit event missing")
	}
	// Status lookup is scoped to business A.
	if _, err := svc.ExportStatus(ctx, ownerB, businessB, export.ID); err == nil {
		t.Fatal("another tenant read export status")
	}

	generated, err := svc.ProcessPendingExports(ctx, now)
	if err != nil || generated != 1 {
		t.Fatalf("process exports generated = %d, err = %v; want 1", generated, err)
	}
	status, err := svc.ExportStatus(ctx, ownerA, businessA, export.ID)
	if err != nil {
		t.Fatalf("export status: %v", err)
	}
	if status.Status != "completed" || status.ExpiresAt == nil || !status.ExpiresAt.Equal(now.Add(ExportLinkTTL)) {
		t.Fatalf("unexpected export status: %+v", status)
	}
	if repo.eventsOfType("export_generated") != 1 {
		t.Fatal("export_generated audit event missing")
	}

	record, path, err := svc.DownloadExport(ctx, ownerA, businessA, export.ID)
	if err != nil {
		t.Fatalf("download export: %v", err)
	}
	if record.ID != export.ID {
		t.Fatalf("download returned export %s, want %s", record.ID, export.ID)
	}
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open export zip: %v", err)
	}
	defer reader.Close()
	entries := map[string]string{}
	for _, file := range reader.File {
		handle, err := file.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", file.Name, err)
		}
		content, err := io.ReadAll(handle)
		_ = handle.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", file.Name, err)
		}
		entries[file.Name] = string(content)
	}
	for _, required := range []string{"manifest.json", "data/customers.json", "data/orders.json", "csv/customers.csv"} {
		if _, ok := entries[required]; !ok {
			t.Fatalf("export zip missing %s", required)
		}
	}
	customersJSON := entries["data/customers.json"]
	if !strings.Contains(customersJSON, "Ada") || strings.Contains(customersJSON, "Other Tenant") {
		t.Fatalf("export was not isolated to business A: %s", customersJSON)
	}
	manifest, _ := entries["manifest.json"]
	if !strings.Contains(manifest, `"format_version": "1.0"`) || !strings.Contains(manifest, businessA.String()) {
		t.Fatalf("manifest missing format or business id: %s", manifest)
	}
	if strings.Contains(manifest, businessB.String()) {
		t.Fatal("manifest leaked another business id")
	}

	// Expiry removes the file and rejects downloads.
	later := now.Add(ExportLinkTTL + time.Minute)
	svc.SetClock(func() time.Time { return later })
	expiredCount, err := svc.ProcessPendingExports(ctx, later)
	if err != nil || expiredCount != 0 {
		t.Fatalf("expire pass generated = %d, err = %v", expiredCount, err)
	}
	status, err = svc.ExportStatus(ctx, ownerA, businessA, export.ID)
	if err != nil {
		t.Fatalf("expired status: %v", err)
	}
	if status.Status != "expired" {
		t.Fatalf("status after expiry = %q, want expired", status.Status)
	}
	if _, _, err := svc.DownloadExport(ctx, ownerA, businessA, export.ID); apperrors.KindOf(err) != apperrors.KindConflict {
		t.Fatalf("expired download error = %v, want conflict", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expired export file still exists: %v", err)
	}
}

type fakeMediaDeleter struct {
	mu        sync.Mutex
	failures  int
	deleted   []string
	failFirst bool
}

func (d *fakeMediaDeleter) Delete(ctx context.Context, publicURL string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failFirst {
		d.failures++
		if d.failures == 1 {
			return errors.New("temporary media provider error")
		}
	}
	d.deleted = append(d.deleted, publicURL)
	return nil
}

func TestMediaCleanupRetriesThenCompletes(t *testing.T) {
	repo, svc, _, businessID := newDeletionFixture()
	ctx := context.Background()
	urls, _ := json.Marshal([]string{"https://media.example/a.jpg", "https://media.example/b.jpg"})
	job := &models.MediaCleanupJob{
		ID: uuid.New(), BusinessID: &businessID, URLs: models.JSONB(urls),
		Status: "pending", NextAttemptAt: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
	}
	repo.cleanupJobs[job.ID] = job
	deleter := &fakeMediaDeleter{failFirst: true}
	svc.AddMediaDeleter(deleter)

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })
	completed, err := svc.ProcessMediaCleanupJobs(ctx, now, 10)
	if err == nil || completed != 0 {
		t.Fatalf("first cleanup pass completed = %d, err = %v; want error", completed, err)
	}
	stored := repo.cleanupJobs[job.ID]
	if stored.Status != "pending" || stored.Attempts != 1 || !stored.NextAttemptAt.After(now) {
		t.Fatalf("failed job not scheduled for retry: %+v", stored)
	}
	if repo.eventsOfType("purge_failed") == 0 {
		t.Fatal("retry audit event missing")
	}

	// Before the retry time the job is not due.
	completed, err = svc.ProcessMediaCleanupJobs(ctx, now.Add(time.Minute), 10)
	if err != nil || completed != 0 {
		t.Fatalf("early retry completed = %d, err = %v; want 0", completed, err)
	}

	// At the retry time deletion succeeds.
	retryAt := stored.NextAttemptAt
	completed, err = svc.ProcessMediaCleanupJobs(ctx, retryAt, 10)
	if err != nil || completed != 1 {
		t.Fatalf("retry cleanup completed = %d, err = %v; want 1", completed, err)
	}
	if repo.cleanupJobs[job.ID].Status != "completed" {
		t.Fatalf("job status = %q, want completed", repo.cleanupJobs[job.ID].Status)
	}
	if len(deleter.deleted) != 2 || repo.eventsOfType("media_cleanup_completed") != 1 {
		t.Fatalf("media deletion incomplete: deleted=%v events=%d", deleter.deleted, repo.eventsOfType("media_cleanup_completed"))
	}
}

func TestExportManifestListsExcludedRecords(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "export.zip")
	businessID := uuid.New()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	tables := map[string][]map[string]any{
		"business":  {{"id": businessID.String(), "name": "Shop"}},
		"customers": {{"id": "c1", "first_name": "Ada"}},
	}
	if _, err := writeExportZip(path, businessID, now, tables); err != nil {
		t.Fatalf("write export zip: %v", err)
	}
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	names := make([]string, 0, len(reader.File))
	for _, file := range reader.File {
		names = append(names, file.Name)
	}
	sort.Strings(names)
	expected := []string{"csv/customers.csv", "data/business.json", "data/customers.json", "manifest.json"}
	if strings.Join(names, ",") != strings.Join(expected, ",") {
		t.Fatalf("zip entries = %v, want %v", names, expected)
	}
}
