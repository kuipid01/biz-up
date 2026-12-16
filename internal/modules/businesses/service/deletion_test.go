package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type fakeDeletionRepository struct {
	business  *models.Business
	member    *models.BusinessMember
	finalized []uuid.UUID
}

func (f *fakeDeletionRepository) ActiveMembership(ctx context.Context, userID, businessID uuid.UUID) (bool, error) {
	return f.member != nil && f.member.UserID == userID && f.business.Status == models.BusinessStatusActive, nil
}

func (f *fakeDeletionRepository) WorkspaceMembership(ctx context.Context, userID, businessID uuid.UUID) (*models.Business, *models.BusinessMember, error) {
	if f.business == nil || f.business.ID != businessID || f.member == nil || f.member.UserID != userID {
		return f.business, nil, nil
	}
	return f.business, f.member, nil
}

func (f *fakeDeletionRepository) CanManage(ctx context.Context, userID, businessID uuid.UUID) (bool, error) {
	if f.member == nil || f.member.UserID != userID || f.business.Status != models.BusinessStatusActive {
		return false, nil
	}
	return f.member.Role == models.BusinessRoleOwner || f.member.Role == models.BusinessRoleAdmin, nil
}

func (f *fakeDeletionRepository) ByIDForUser(ctx context.Context, userID, businessID uuid.UUID) (*models.Business, error) {
	if f.business != nil && f.business.ID == businessID {
		return f.business, nil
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
	for key, value := range updates {
		switch key {
		case "status":
			f.business.Status = value.(models.BusinessStatus)
		case "deletion_requested_at":
			if value == nil {
				f.business.DeletionRequestedAt = nil
			} else {
				v := value.(time.Time)
				f.business.DeletionRequestedAt = &v
			}
		case "deletion_scheduled_for":
			if value == nil {
				f.business.DeletionScheduledFor = nil
			} else {
				v := value.(time.Time)
				f.business.DeletionScheduledFor = &v
			}
		case "deletion_requested_by":
			if value == nil {
				f.business.DeletionRequestedBy = nil
			} else {
				v := value.(uuid.UUID)
				f.business.DeletionRequestedBy = &v
			}
		}
	}
	return f.business, nil
}

func (f *fakeDeletionRepository) DeleteBusiness(ctx context.Context, businessID uuid.UUID) error {
	return nil
}

func (f *fakeDeletionRepository) ListPendingDeletionsForOwner(ctx context.Context, userID uuid.UUID, limit int) ([]models.Business, error) {
	if f.business != nil && f.business.Status == models.BusinessStatusPendingDeletion && f.member.Role == models.BusinessRoleOwner {
		return []models.Business{*f.business}, nil
	}
	return nil, nil
}

func (f *fakeDeletionRepository) DueForDeletion(ctx context.Context, now time.Time, limit int) ([]models.Business, error) {
	if f.business != nil && f.business.Status == models.BusinessStatusPendingDeletion &&
		f.business.DeletionScheduledFor != nil && !now.Before(*f.business.DeletionScheduledFor) {
		return []models.Business{*f.business}, nil
	}
	return nil, nil
}

func (f *fakeDeletionRepository) FinalizeBusinessDeletion(ctx context.Context, businessID uuid.UUID, now time.Time) error {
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
	if f.member != nil {
		return []uuid.UUID{f.member.UserID}, nil
	}
	return nil, nil
}

func newTestDeletionService() (*Service, uuid.UUID, uuid.UUID) {
	repo, svc, ownerID, businessID, _ := newDeletionFixture()
	_ = repo
	return svc, ownerID, businessID
}

func newDeletionFixture() (*fakeDeletionRepository, *Service, uuid.UUID, uuid.UUID, uuid.UUID) {
	ownerID := uuid.New()
	businessID := uuid.New()
	joined := time.Now().UTC().Add(-time.Hour)
	repo := &fakeDeletionRepository{
		business: &models.Business{ID: businessID, Name: "Test Shop", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive},
		member:   &models.BusinessMember{UserID: ownerID, BusinessID: businessID, Role: models.BusinessRoleOwner, Status: models.MembershipStatusActive, JoinedAt: &joined},
	}
	return repo, New(repo), ownerID, businessID, uuid.New()
}

func TestRequestDeletionStartsSevenDayRecovery(t *testing.T) {
	svc, ownerID, businessID := newTestDeletionService()
	ctx := context.Background()
	before := time.Now().UTC()

	business, err := svc.RequestDeletionForUser(ctx, ownerID, businessID)
	if err != nil {
		t.Fatalf("request deletion: %v", err)
	}
	if business.Status != models.BusinessStatusPendingDeletion {
		t.Fatalf("status = %q, want pending_deletion", business.Status)
	}
	if business.DeletionScheduledFor == nil {
		t.Fatal("deletion_scheduled_for was not set")
	}
	window := business.DeletionScheduledFor.Sub(before)
	if window < DeletionRecoveryPeriod-2*time.Second || window > DeletionRecoveryPeriod+2*time.Second {
		t.Fatalf("recovery window = %v, want about %v", window, DeletionRecoveryPeriod)
	}

	// Repeating the request keeps the same schedule.
	again, err := svc.RequestDeletionForUser(ctx, ownerID, businessID)
	if err != nil {
		t.Fatalf("repeat request: %v", err)
	}
	if !again.DeletionScheduledFor.Equal(*business.DeletionScheduledFor) {
		t.Fatal("repeat request changed the deletion schedule")
	}
}

func TestOnlyOwnerCanRequestDeletion(t *testing.T) {
	repo, svc, _, businessID, _ := newDeletionFixture()
	adminID := uuid.New()
	repo.member.UserID = adminID
	repo.member.Role = models.BusinessRoleAdmin

	_, err := svc.RequestDeletionForUser(context.Background(), adminID, businessID)
	if err == nil || apperrors.KindOf(err) != apperrors.KindForbidden {
		t.Fatalf("admin request error = %v, want forbidden", err)
	}
	if repo.business.Status != models.BusinessStatusActive {
		t.Fatal("admin request changed the workspace status")
	}
}

func TestCancelDeletionRestoresWithinRecoveryWindow(t *testing.T) {
	svc, ownerID, businessID := newTestDeletionService()
	ctx := context.Background()
	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID); err != nil {
		t.Fatalf("request deletion: %v", err)
	}
	restored, err := svc.CancelDeletionForUser(ctx, ownerID, businessID)
	if err != nil {
		t.Fatalf("cancel deletion: %v", err)
	}
	if restored.Status != models.BusinessStatusActive || restored.DeletionScheduledFor != nil {
		t.Fatalf("restored state = %+v, want active with no schedule", restored)
	}
	// Cancelling again is not valid because the workspace is no longer pending.
	if _, err := svc.CancelDeletionForUser(ctx, ownerID, businessID); err == nil {
		t.Fatal("expected cancelling an active workspace to fail")
	}
}

func TestCancelDeletionAfterWindowEndsIsRejected(t *testing.T) {
	repo, svc, ownerID, businessID, _ := newDeletionFixture()
	ctx := context.Background()
	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID); err != nil {
		t.Fatalf("request deletion: %v", err)
	}
	past := time.Now().UTC().Add(-time.Second)
	repo.business.DeletionScheduledFor = &past
	_, err := svc.CancelDeletionForUser(ctx, ownerID, businessID)
	if err == nil || apperrors.KindOf(err) != apperrors.KindConflict {
		t.Fatalf("late cancel error = %v, want conflict", err)
	}
	if repo.business.Status != models.BusinessStatusPendingDeletion {
		t.Fatal("late cancel changed the pending status")
	}
}

func TestFinalizeDueDeletionsOnlyRunsForDueWorkspaces(t *testing.T) {
	repo, svc, ownerID, businessID, _ := newDeletionFixture()
	ctx := context.Background()
	if _, err := svc.RequestDeletionForUser(ctx, ownerID, businessID); err != nil {
		t.Fatalf("request deletion: %v", err)
	}

	// Before the deadline nothing runs.
	count, err := svc.FinalizeDueDeletions(ctx, time.Now().UTC(), 50)
	if err != nil {
		t.Fatalf("early finalize: %v", err)
	}
	if count != 0 || len(repo.finalized) != 0 {
		t.Fatalf("early finalize ran %d times, want 0", len(repo.finalized))
	}

	// At the deadline the workspace finalises once.
	due := repo.business.DeletionScheduledFor.Add(time.Second)
	count, err = svc.FinalizeDueDeletions(ctx, due, 50)
	if err != nil {
		t.Fatalf("due finalize: %v", err)
	}
	if count != 1 || len(repo.finalized) != 1 || repo.finalized[0] != businessID {
		t.Fatalf("due finalize = %d, finalized=%v, want the workspace once", count, repo.finalized)
	}

	repo.business.Status = models.BusinessStatusClosed
	count, _ = svc.FinalizeDueDeletions(ctx, due, 50)
	if count != 0 {
		t.Fatalf("closed workspace finalized again: %d", count)
	}
}
