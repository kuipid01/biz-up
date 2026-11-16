package staff

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type MemberView struct {
	ID          uuid.UUID    `json:"id"`
	UserID      uuid.UUID    `json:"user_id"`
	FirstName   string       `json:"first_name"`
	LastName    string       `json:"last_name"`
	Email       string       `json:"email"`
	Phone       string       `json:"phone"`
	Role        string       `json:"role"`
	Status      string       `json:"status"`
	Permissions models.JSONB `json:"permissions"`
	JobTitle    string       `json:"job_title"`
	Department  string       `json:"department"`
	JoinedAt    *time.Time   `json:"joined_at,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
}

type JobView struct {
	Job
	AssigneeFirstName string `json:"assignee_first_name"`
	AssigneeLastName  string `json:"assignee_last_name"`
	AssigneeEmail     string `json:"assignee_email"`
}

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) DB() *gorm.DB { return r.db }

func (r *Repository) OwnerUserID(ctx context.Context, businessID uuid.UUID) (uuid.UUID, error) {
	var member models.BusinessMember
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND role = ? AND status = ? AND joined_at IS NOT NULL", businessID, models.BusinessRoleOwner, models.MembershipStatusActive).
		Order("created_at ASC").First(&member).Error
	if err != nil {
		return uuid.Nil, err
	}
	return member.UserID, nil
}

func (r *Repository) OwnedWorkspaceIDs(ctx context.Context, businessID uuid.UUID) ([]uuid.UUID, error) {
	ownerID, err := r.OwnerUserID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	err = r.db.WithContext(ctx).Model(&models.BusinessMember{}).
		Where("user_id = ? AND role = ? AND status = ? AND joined_at IS NOT NULL", ownerID, models.BusinessRoleOwner, models.MembershipStatusActive).
		Pluck("business_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list owned workspaces: %w", err)
	}
	return ids, nil
}

// CountDistinctStaff counts unique people across every workspace owned by the
// same account. The owner is not a paid seat; a person added to two workspaces
// still consumes one seat.
func (r *Repository) CountDistinctStaff(ctx context.Context, workspaceIDs []uuid.UUID) (int64, error) {
	if len(workspaceIDs) == 0 {
		return 0, nil
	}
	var count int64
	err := r.db.WithContext(ctx).Model(&models.BusinessMember{}).
		Where("business_id IN ? AND role <> ? AND status IN ?", workspaceIDs, models.BusinessRoleOwner,
			[]models.MembershipStatus{models.MembershipStatusActive, models.MembershipStatusSuspended}).
		Distinct("user_id").Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("count staff seats: %w", err)
	}
	return count, nil
}

func (r *Repository) CountPendingInvitations(ctx context.Context, workspaceIDs []uuid.UUID) (int64, error) {
	if len(workspaceIDs) == 0 {
		return 0, nil
	}
	var count int64
	err := r.db.WithContext(ctx).Model(&Invitation{}).
		Where("business_id IN ? AND status = ? AND expires_at > ?", workspaceIDs, InvitationPending, time.Now().UTC()).
		Distinct("LOWER(email)").Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("count pending staff invitations: %w", err)
	}
	return count, nil
}

func (r *Repository) ListMembers(ctx context.Context, businessID uuid.UUID, search string) ([]MemberView, error) {
	var rows []MemberView
	query := r.db.WithContext(ctx).Table("business_members").
		Select(`business_members.id, business_members.user_id,
			users.first_name, users.last_name, users.email, users.phone,
			business_members.role, business_members.status,
			business_members.permissions, business_members.job_title,
			business_members.department, business_members.joined_at,
			business_members.created_at`).
		Joins("JOIN users ON users.id = business_members.user_id AND users.deleted_at IS NULL").
		Where("business_members.business_id = ? AND business_members.status <> ?", businessID, models.MembershipStatusRemoved)
	if term := strings.TrimSpace(search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where("(users.first_name || ' ' || users.last_name) ILIKE ? OR users.email ILIKE ? OR business_members.job_title ILIKE ?", pattern, pattern, pattern)
	}
	err := query.Order("business_members.role = 'owner' DESC, business_members.created_at ASC").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list staff: %w", err)
	}
	return rows, nil
}

func (r *Repository) MemberByID(ctx context.Context, businessID, memberID uuid.UUID) (*MemberView, error) {
	var row MemberView
	err := r.db.WithContext(ctx).Table("business_members").
		Select(`business_members.id, business_members.user_id,
			users.first_name, users.last_name, users.email, users.phone,
			business_members.role, business_members.status,
			business_members.permissions, business_members.job_title,
			business_members.department, business_members.joined_at,
			business_members.created_at`).
		Joins("JOIN users ON users.id = business_members.user_id").
		Where("business_members.id = ? AND business_members.business_id = ?", memberID, businessID).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("staff member not found"))
		}
		return nil, fmt.Errorf("load staff member: %w", err)
	}
	return &row, nil
}

func (r *Repository) CountOwners(ctx context.Context, businessID uuid.UUID) (int64, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&models.BusinessMember{}).
		Where("business_id = ? AND role = ? AND status = ?", businessID, models.BusinessRoleOwner, models.MembershipStatusActive).
		Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("count owners: %w", err)
	}
	return count, nil
}

func (r *Repository) UpdateMember(ctx context.Context, businessID, memberID uuid.UUID, updates map[string]any) error {
	result := r.db.WithContext(ctx).Model(&models.BusinessMember{}).
		Where("id = ? AND business_id = ?", memberID, businessID).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("update staff member: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("staff member not found"))
	}
	return nil
}

func (r *Repository) RemoveMember(ctx context.Context, businessID, memberID uuid.UUID) error {
	return r.UpdateMember(ctx, businessID, memberID, map[string]any{
		"status": models.MembershipStatusRemoved,
	})
}

func (r *Repository) UserByID(ctx context.Context, userID uuid.UUID) (*models.User, error) {
	var user models.User
	err := r.db.WithContext(ctx).First(&user, "id = ?", userID).Error
	if err != nil {
		return nil, fmt.Errorf("find user: %w", err)
	}
	return &user, nil
}

func (r *Repository) UserByEmail(ctx context.Context, email string) (*models.User, error) {
	var user models.User
	err := r.db.WithContext(ctx).Where("email = ?", strings.ToLower(strings.TrimSpace(email))).First(&user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("find invited user: %w", err)
	}
	return &user, nil
}

func (r *Repository) ExistingMembership(ctx context.Context, businessID, userID uuid.UUID) (*models.BusinessMember, error) {
	var member models.BusinessMember
	err := r.db.WithContext(ctx).Where("business_id = ? AND user_id = ?", businessID, userID).First(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("check existing membership: %w", err)
	}
	return &member, nil
}

func (r *Repository) CreateInvitedMembership(ctx context.Context, businessID, userID uuid.UUID, role string, permissions models.JSONB, jobTitle, department string) error {
	member := models.BusinessMember{
		UserID: userID, BusinessID: businessID,
		Role: models.BusinessRole(role), Status: models.MembershipStatusInvited,
		Permissions: permissions, JobTitle: jobTitle, Department: department,
	}
	if err := r.db.WithContext(ctx).Create(&member).Error; err != nil {
		return fmt.Errorf("create invited membership: %w", err)
	}
	return nil
}

func (r *Repository) ReactivateInvitedMembership(ctx context.Context, businessID, userID uuid.UUID, role string, permissions models.JSONB, jobTitle, department string) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&models.BusinessMember{}).
		Where("business_id = ? AND user_id = ? AND status IN ?", businessID, userID,
			[]models.MembershipStatus{models.MembershipStatusInvited, models.MembershipStatusRemoved}).
		Updates(map[string]any{
			"role": role, "status": models.MembershipStatusInvited, "joined_at": nil,
			"permissions": permissions, "job_title": jobTitle, "department": department,
			"updated_at": now,
		})
	if result.Error != nil {
		return fmt.Errorf("prepare invited membership: %w", result.Error)
	}
	return nil
}

func (r *Repository) CreateInvitation(ctx context.Context, invitation *Invitation) error {
	if err := r.db.WithContext(ctx).Create(invitation).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return apperrors.Conflict(fmt.Errorf("this email already has a pending invitation"))
		}
		return fmt.Errorf("create staff invitation: %w", err)
	}
	return nil
}

func (r *Repository) ListInvitations(ctx context.Context, businessID uuid.UUID) ([]Invitation, error) {
	var rows []Invitation
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND status = ? AND expires_at > ?", businessID, InvitationPending, time.Now().UTC()).
		Order("created_at DESC").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list staff invitations: %w", err)
	}
	return rows, nil
}

func (r *Repository) InvitationByID(ctx context.Context, businessID, invitationID uuid.UUID) (*Invitation, error) {
	var row Invitation
	err := r.db.WithContext(ctx).Where("id = ? AND business_id = ?", invitationID, businessID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("invitation not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("load invitation: %w", err)
	}
	return &row, nil
}

func (r *Repository) InvitationByTokenHash(ctx context.Context, tokenHash string) (*Invitation, error) {
	var row Invitation
	err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("invitation not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("load invitation: %w", err)
	}
	return &row, nil
}

func (r *Repository) UpdateInvitation(ctx context.Context, id uuid.UUID, updates map[string]any) error {
	if err := r.db.WithContext(ctx).Model(&Invitation{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return fmt.Errorf("update invitation: %w", err)
	}
	return nil
}

func (r *Repository) AcceptInvitation(ctx context.Context, invitation *Invitation, member *models.BusinessMember) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		result := tx.Model(&models.BusinessMember{}).
			Where("business_id = ? AND user_id = ?", invitation.BusinessID, member.UserID).
			Updates(map[string]any{
				"role": invitation.Role, "status": models.MembershipStatusActive,
				"permissions": invitation.Permissions, "job_title": invitation.JobTitle,
				"department": invitation.Department, "joined_at": now, "updated_at": now,
			})
		if result.Error != nil {
			return fmt.Errorf("activate membership: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			member.Role = models.BusinessRole(invitation.Role)
			member.Status = models.MembershipStatusActive
			member.Permissions = invitation.Permissions
			member.JobTitle = invitation.JobTitle
			member.Department = invitation.Department
			member.JoinedAt = &now
			if err := tx.Create(member).Error; err != nil {
				return fmt.Errorf("create membership: %w", err)
			}
		}
		if err := tx.Model(&Invitation{}).Where("id = ?", invitation.ID).Updates(map[string]any{
			"status": InvitationAccepted, "accepted_at": now, "updated_at": now,
		}).Error; err != nil {
			return fmt.Errorf("mark invitation accepted: %w", err)
		}
		return nil
	})
}

func (r *Repository) BusinessName(ctx context.Context, businessID uuid.UUID) (string, error) {
	var name string
	err := r.db.WithContext(ctx).Model(&models.Business{}).Where("id = ?", businessID).Pluck("name", &name).Error
	if err != nil {
		return "", fmt.Errorf("load business name: %w", err)
	}
	return name, nil
}

func (r *Repository) CreateJob(ctx context.Context, job *Job) error {
	if err := r.db.WithContext(ctx).Create(job).Error; err != nil {
		return fmt.Errorf("create job: %w", err)
	}
	return nil
}

func (r *Repository) ListJobs(ctx context.Context, businessID uuid.UUID, filter JobFilter) ([]JobView, int64, error) {
	query := r.db.WithContext(ctx).Table("jobs").Where("jobs.business_id = ?", businessID)
	if filter.Status != "" && filter.Status != "all" {
		query = query.Where("jobs.status = ?", filter.Status)
	}
	if filter.AssigneeID != nil {
		query = query.Where("jobs.assignee_id = ?", *filter.AssigneeID)
	}
	if term := strings.TrimSpace(filter.Search); term != "" {
		pattern := "%" + term + "%"
		query = query.Where("jobs.title ILIKE ? OR jobs.description ILIKE ?", pattern, pattern)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count jobs: %w", err)
	}
	var rows []JobView
	err := query.Select(`jobs.*, COALESCE(users.first_name, '') AS assignee_first_name,
		COALESCE(users.last_name, '') AS assignee_last_name, COALESCE(users.email, '') AS assignee_email`).
		Joins("LEFT JOIN users ON users.id = jobs.assignee_id").
		Order("CASE jobs.status WHEN 'open' THEN 0 WHEN 'in_progress' THEN 1 WHEN 'blocked' THEN 2 ELSE 3 END, jobs.created_at DESC").
		Limit(filter.Limit).Offset(filter.Offset).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("list jobs: %w", err)
	}
	return rows, total, nil
}

func (r *Repository) JobByID(ctx context.Context, businessID, jobID uuid.UUID) (*Job, error) {
	var job Job
	err := r.db.WithContext(ctx).Where("id = ? AND business_id = ?", jobID, businessID).First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("job not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("load job: %w", err)
	}
	return &job, nil
}

func (r *Repository) UpdateJob(ctx context.Context, businessID, jobID uuid.UUID, updates map[string]any) (*Job, error) {
	result := r.db.WithContext(ctx).Model(&Job{}).Where("id = ? AND business_id = ?", jobID, businessID).Updates(updates)
	if result.Error != nil {
		return nil, fmt.Errorf("update job: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, apperrors.NotFound(fmt.Errorf("job not found"))
	}
	return r.JobByID(ctx, businessID, jobID)
}

func (r *Repository) MemberExists(ctx context.Context, businessID, userID uuid.UUID) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&models.BusinessMember{}).
		Where("business_id = ? AND user_id = ? AND status = ?", businessID, userID, models.MembershipStatusActive).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check job assignee: %w", err)
	}
	return count > 0, nil
}
