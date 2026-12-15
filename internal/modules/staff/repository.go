package staff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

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
	LastUsedAt  *time.Time   `json:"last_used_at,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
}

func (member MemberView) PermissionList() []string {
	values := []string{}
	if len(member.Permissions) > 0 {
		_ = json.Unmarshal(member.Permissions, &values)
	}
	return values
}

type JobView struct {
	Job
	AssigneeFirstName string `json:"assignee_first_name"`
	AssigneeLastName  string `json:"assignee_last_name"`
	AssigneeEmail     string `json:"assignee_email"`
}

type membershipRow struct {
	BusinessID   uuid.UUID    `gorm:"column:business_id"`
	BusinessName string       `gorm:"column:business_name"`
	BusinessType string       `gorm:"column:business_type"`
	Currency     string       `gorm:"column:currency"`
	Role         string       `gorm:"column:role"`
	Status       string       `gorm:"column:status"`
	Permissions  models.JSONB `gorm:"column:permissions"`
	JoinedAt     *time.Time   `gorm:"column:joined_at"`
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
	err := r.db.WithContext(ctx).Model(&models.BusinessInvitation{}).
		Where("business_id IN ? AND status = ? AND expires_at > ?", workspaceIDs, InvitationPending, time.Now().UTC()).
		Distinct("user_id").Count(&count).Error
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
			business_members.last_used_at, business_members.created_at`).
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
			business_members.last_used_at, business_members.created_at`).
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
	updates["updated_at"] = time.Now().UTC()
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

// CreateStub creates the account placeholder behind an invitation. It has no
// password and no verification; the person claims it by accepting with a
// password or by signing in with Google.
func (r *Repository) CreateStub(ctx context.Context, firstName, lastName, email string) (*models.User, error) {
	user := &models.User{
		FirstName: strings.TrimSpace(firstName),
		LastName:  strings.TrimSpace(lastName),
		Email:     strings.ToLower(strings.TrimSpace(email)),
	}
	if user.FirstName == "" {
		user.FirstName = "Invited"
	}
	if user.LastName == "" {
		user.LastName = "Member"
	}
	if err := r.db.WithContext(ctx).Create(user).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return r.UserByEmail(ctx, email)
		}
		return nil, fmt.Errorf("create invited account: %w", err)
	}
	return user, nil
}

// ClaimStub sets the first password on an invited placeholder account and
// proves the email at the same time (the invitation link was delivered to it).
func (r *Repository) ClaimStub(ctx context.Context, userID uuid.UUID, passwordHash, firstName, lastName string) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND password_hash IS NULL AND google_subject IS NULL", userID).
		Updates(map[string]any{
			"password_hash":     passwordHash,
			"first_name":        firstName,
			"last_name":         lastName,
			"email_verified_at": now,
			"updated_at":        now,
		})
	if result.Error != nil {
		return fmt.Errorf("claim invited account: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.WithCode(
			apperrors.Conflict(fmt.Errorf("this account has already been claimed")),
			"account_claimed", "This account has already been set up. Sign in to continue.",
		)
	}
	return nil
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

func (r *Repository) InvitedMembership(ctx context.Context, businessID, userID, actorID uuid.UUID, role string, permissions []string, jobTitle, department string) error {
	encoded, err := json.Marshal(permissions)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	member := models.BusinessMember{
		UserID: userID, BusinessID: businessID,
		Role: models.BusinessRole(role), Status: models.MembershipStatusInvited,
		Permissions: models.JSONB(encoded), JobTitle: jobTitle, Department: department,
		InvitedBy: &actorID,
	}
	err = r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "business_id"}, {Name: "user_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"role":        role,
			"status":      models.MembershipStatusInvited,
			"permissions": models.JSONB(encoded),
			"job_title":   jobTitle,
			"department":  department,
			"invited_by":  actorID,
			"joined_at":   nil,
			"updated_at":  now,
		}),
	}).Create(&member).Error
	if err != nil {
		return fmt.Errorf("prepare invited membership: %w", err)
	}
	return nil
}

func (r *Repository) CreateInvitation(ctx context.Context, invitation *models.BusinessInvitation) error {
	if err := r.db.WithContext(ctx).Create(invitation).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return apperrors.WithCode(
				apperrors.Conflict(fmt.Errorf("this person already has a pending invitation")),
				"staff_invitation_pending",
				"This person already has a pending invitation. Resend it instead.",
			)
		}
		return fmt.Errorf("create staff invitation: %w", err)
	}
	return nil
}

func (r *Repository) invitationQuery(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).Table("business_invitations bi").
		Select(`bi.*, users.email, users.first_name, users.last_name,
			COALESCE(business_members.job_title, '') AS job_title,
			COALESCE(business_members.department, '') AS department`).
		Joins("JOIN users ON users.id = bi.user_id AND users.deleted_at IS NULL").
		Joins("LEFT JOIN business_members ON business_members.business_id = bi.business_id AND business_members.user_id = bi.user_id")
}

func (r *Repository) ListInvitations(ctx context.Context, businessID uuid.UUID) ([]InvitationView, error) {
	var rows []invitationRow
	err := r.invitationQuery(ctx).
		Where("bi.business_id = ? AND bi.status = ? AND bi.expires_at > ?", businessID, InvitationPending, time.Now().UTC()).
		Order("bi.created_at DESC").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list staff invitations: %w", err)
	}
	views := make([]InvitationView, 0, len(rows))
	for _, row := range rows {
		views = append(views, row.view())
	}
	return views, nil
}

func (r *Repository) InvitationByID(ctx context.Context, businessID, invitationID uuid.UUID) (*InvitationView, error) {
	var row invitationRow
	err := r.invitationQuery(ctx).Where("bi.business_id = ? AND bi.id = ?", businessID, invitationID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("invitation not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("load invitation: %w", err)
	}
	view := row.view()
	return &view, nil
}

func (r *Repository) InvitationByTokenHash(ctx context.Context, tokenHash string) (*InvitationView, error) {
	var row invitationRow
	err := r.invitationQuery(ctx).
		Where("bi.token_hash = ?", tokenHash).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("invitation not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("load invitation: %w", err)
	}
	view := row.view()
	return &view, nil
}

func (r *Repository) UpdateInvitation(ctx context.Context, id uuid.UUID, updates map[string]any) error {
	updates["updated_at"] = time.Now().UTC()
	if err := r.db.WithContext(ctx).Model(&models.BusinessInvitation{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return fmt.Errorf("update invitation: %w", err)
	}
	return nil
}

// AcceptInvitation atomically activates the membership and consumes the
// invitation. The row is locked so a copied link cannot be accepted twice.
func (r *Repository) AcceptInvitation(ctx context.Context, invitationID uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		var invitation models.BusinessInvitation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", invitationID).First(&invitation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("invitation not found"))
			}
			return fmt.Errorf("lock invitation: %w", err)
		}
		if invitation.Status != models.InvitationStatusPending || !invitation.ExpiresAt.After(now) {
			return apperrors.Conflict(fmt.Errorf("this invitation has expired or is no longer valid"))
		}
		result := tx.Model(&models.BusinessInvitation{}).
			Where("id = ? AND status = ?", invitation.ID, models.InvitationStatusPending).
			Updates(map[string]any{
				"status": models.InvitationStatusAccepted, "accepted_at": now, "updated_at": now,
			})
		if result.Error != nil {
			return fmt.Errorf("mark invitation accepted: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return apperrors.Conflict(fmt.Errorf("this invitation is no longer valid"))
		}

		member := models.BusinessMember{
			UserID: invitation.UserID, BusinessID: invitation.BusinessID,
			Role: invitation.Role, Status: models.MembershipStatusActive,
			Permissions: invitation.Permissions, JoinedAt: &now,
			InvitedBy: &invitation.InvitedBy, LastUsedAt: &now,
		}
		err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "business_id"}, {Name: "user_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"role":         invitation.Role,
				"status":       models.MembershipStatusActive,
				"permissions":  invitation.Permissions,
				"joined_at":    now,
				"invited_by":   invitation.InvitedBy,
				"last_used_at": now,
				"updated_at":   now,
			}),
		}).Create(&member).Error
		if err != nil {
			return fmt.Errorf("activate membership: %w", err)
		}
		return recordAudit(tx, invitation.BusinessID, &invitation.UserID, &invitation.UserID, "invitation.accepted", map[string]any{
			"invitation_id": invitation.ID,
			"role":          invitation.Role,
		})
	})
}

func (r *Repository) DeclineInvitation(ctx context.Context, invitationID, userID uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		var invitation models.BusinessInvitation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ?", invitationID, userID).First(&invitation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("invitation not found"))
			}
			return fmt.Errorf("load invitation: %w", err)
		}
		if invitation.Status != models.InvitationStatusPending {
			return apperrors.Conflict(fmt.Errorf("this invitation is no longer pending"))
		}
		if err := tx.Model(&models.BusinessInvitation{}).Where("id = ?", invitation.ID).
			Updates(map[string]any{"status": models.InvitationStatusRevoked, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("decline invitation: %w", err)
		}
		if err := tx.Model(&models.BusinessMember{}).
			Where("business_id = ? AND user_id = ? AND status = ?", invitation.BusinessID, userID, models.MembershipStatusInvited).
			Updates(map[string]any{"status": models.MembershipStatusRemoved, "updated_at": now}).Error; err != nil {
			return fmt.Errorf("remove invitation membership: %w", err)
		}
		return recordAudit(tx, invitation.BusinessID, &userID, &userID, "invitation.declined", map[string]any{
			"invitation_id": invitation.ID,
		})
	})
}

func (r *Repository) RemoveInvitedMembership(ctx context.Context, businessID, userID uuid.UUID) error {
	return r.db.WithContext(ctx).Model(&models.BusinessMember{}).
		Where("business_id = ? AND user_id = ? AND status = ?", businessID, userID, models.MembershipStatusInvited).
		Updates(map[string]any{
			"status": models.MembershipStatusRemoved, "updated_at": time.Now().UTC(),
		}).Error
}

func (r *Repository) PendingInvitationsForUser(ctx context.Context, userID uuid.UUID) ([]PendingInvitation, error) {
	rows := make([]PendingInvitation, 0)
	err := r.db.WithContext(ctx).Table("business_invitations bi").
		Select(`bi.id, bi.business_id, businesses.name AS business_name,
			users.email, bi.role, COALESCE(business_members.job_title, '') AS job_title,
			COALESCE(business_members.department, '') AS department,
			bi.expires_at, bi.created_at`).
		Joins("JOIN businesses ON businesses.id = bi.business_id AND businesses.deleted_at IS NULL").
		Joins("JOIN users ON users.id = bi.user_id").
		Joins("LEFT JOIN business_members ON business_members.business_id = bi.business_id AND business_members.user_id = bi.user_id").
		Where("bi.user_id = ? AND bi.status = ? AND bi.expires_at > ?", userID, InvitationPending, time.Now().UTC()).
		Order("bi.created_at DESC").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list pending invitations: %w", err)
	}
	return rows, nil
}

func (r *Repository) ContextMemberships(ctx context.Context, userID uuid.UUID) ([]membershipRow, error) {
	var rows []membershipRow
	err := r.db.WithContext(ctx).Table("business_members").
		Select(`business_members.business_id, businesses.name AS business_name,
			businesses.business_type, businesses.currency,
			business_members.role, business_members.status,
			business_members.permissions, business_members.joined_at`).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where("business_members.user_id = ? AND business_members.status = ? AND business_members.joined_at IS NOT NULL AND businesses.status = ?",
			userID, models.MembershipStatusActive, models.BusinessStatusActive).
		Order("businesses.created_at ASC, businesses.id ASC").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	return rows, nil
}

func (r *Repository) RecordAudit(ctx context.Context, businessID uuid.UUID, actorID, targetID *uuid.UUID, action string, metadata map[string]any) error {
	return recordAudit(r.db.WithContext(ctx), businessID, actorID, targetID, action, metadata)
}

func recordAudit(tx *gorm.DB, businessID uuid.UUID, actorID, targetID *uuid.UUID, action string, metadata map[string]any) error {
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("encode audit event: %w", err)
	}
	event := models.AuditEvent{
		BusinessID: businessID, ActorUserID: actorID, TargetUserID: targetID,
		Action: action, Metadata: models.JSONB(encoded),
	}
	if err := tx.Create(&event).Error; err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	return nil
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
	rows := make([]JobView, 0)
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
