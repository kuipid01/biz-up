package staff

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
)

const (
	InvitationPending  = "pending"
	InvitationAccepted = "accepted"
	InvitationRevoked  = "revoked"
	InvitationExpired  = "expired"
)

// InvitationView is the API representation of a business invitation. The
// canonical row stores the invited user, so name, email and job details are
// joined from users/business_members and never duplicated.
type InvitationView struct {
	ID          uuid.UUID  `json:"id"`
	BusinessID  uuid.UUID  `json:"business_id"`
	UserID      uuid.UUID  `json:"user_id"`
	Email       string     `json:"email"`
	FirstName   string     `json:"first_name"`
	LastName    string     `json:"last_name"`
	Role        string     `json:"role"`
	Permissions []string   `json:"permissions"`
	JobTitle    string     `json:"job_title"`
	Department  string     `json:"department"`
	Status      string     `json:"status"`
	InvitedBy   uuid.UUID  `json:"invited_by"`
	ExpiresAt   time.Time  `json:"expires_at"`
	AcceptedAt  *time.Time `json:"accepted_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type InvitationPreview struct {
	BusinessID       uuid.UUID `json:"business_id"`
	BusinessName     string    `json:"business_name"`
	Email            string    `json:"email"`
	FirstName        string    `json:"first_name"`
	LastName         string    `json:"last_name"`
	Role             string    `json:"role"`
	JobTitle         string    `json:"job_title"`
	Department       string    `json:"department"`
	RequiresPassword bool      `json:"requires_password"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type PendingInvitation struct {
	ID           uuid.UUID `json:"id"`
	BusinessID   uuid.UUID `json:"business_id"`
	BusinessName string    `json:"business_name"`
	Email        string    `json:"email"`
	Role         string    `json:"role"`
	JobTitle     string    `json:"job_title"`
	Department   string    `json:"department"`
	ExpiresAt    time.Time `json:"expires_at"`
	CreatedAt    time.Time `json:"created_at"`
}

type ContextMembership struct {
	BusinessID   uuid.UUID  `json:"business_id"`
	BusinessName string     `json:"business_name"`
	BusinessType string     `json:"business_type"`
	Currency     string     `json:"currency"`
	Role         string     `json:"role"`
	Status       string     `json:"status"`
	Permissions  []string   `json:"permissions"`
	JoinedAt     *time.Time `json:"joined_at,omitempty"`
}

type MeContext struct {
	User               MeContextUser       `json:"user"`
	Memberships        []ContextMembership `json:"memberships"`
	PendingInvitations int64               `json:"pending_invitations"`
}

type MeContextUser struct {
	ID              uuid.UUID  `json:"id"`
	FirstName       string     `json:"first_name"`
	LastName        string     `json:"last_name"`
	Email           string     `json:"email"`
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty"`
	Phone           string     `json:"phone"`
}

type Job struct {
	ID          uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID  uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	Title       string     `gorm:"type:varchar(200);not null" json:"title"`
	Description string     `gorm:"type:text;not null;default:''" json:"description"`
	JobType     string     `gorm:"type:varchar(40);not null;default:'general'" json:"job_type"`
	Status      string     `gorm:"type:varchar(20);not null;default:'open'" json:"status"`
	Priority    string     `gorm:"type:varchar(20);not null;default:'normal'" json:"priority"`
	AssigneeID  *uuid.UUID `gorm:"type:uuid" json:"assignee_id,omitempty"`
	CreatedBy   *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	RelatedType string     `gorm:"type:varchar(30);not null;default:''" json:"related_type"`
	RelatedID   *uuid.UUID `gorm:"type:uuid" json:"related_id,omitempty"`
	DueAt       *time.Time `json:"due_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (Job) TableName() string { return "jobs" }

type invitationRow struct {
	models.BusinessInvitation
	Email      string `gorm:"column:email"`
	FirstName  string `gorm:"column:first_name"`
	LastName   string `gorm:"column:last_name"`
	JobTitle   string `gorm:"column:job_title"`
	Department string `gorm:"column:department"`
}

func (row invitationRow) view() InvitationView {
	permissions := []string{}
	if len(row.Permissions) > 0 {
		_ = json.Unmarshal(row.Permissions, &permissions)
	}
	return InvitationView{
		ID: row.ID, BusinessID: row.BusinessID, UserID: row.UserID,
		Email: row.Email, FirstName: row.FirstName, LastName: row.LastName,
		Role: string(row.Role), Permissions: permissions,
		JobTitle: row.JobTitle, Department: row.Department,
		Status: string(row.Status), InvitedBy: row.InvitedBy,
		ExpiresAt: row.ExpiresAt, AcceptedAt: row.AcceptedAt, CreatedAt: row.CreatedAt,
	}
}
