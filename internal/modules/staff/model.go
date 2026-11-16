package staff

import (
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

type Invitation struct {
	ID          uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID  uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	Email       string       `gorm:"type:varchar(320);not null" json:"email"`
	FirstName   string       `gorm:"type:varchar(100);not null;default:''" json:"first_name"`
	LastName    string       `gorm:"type:varchar(100);not null;default:''" json:"last_name"`
	Role        string       `gorm:"type:varchar(20);not null;default:'staff'" json:"role"`
	Permissions models.JSONB `gorm:"type:jsonb;not null;default:'[]'" json:"permissions"`
	JobTitle    string       `gorm:"type:varchar(120);not null;default:''" json:"job_title"`
	Department  string       `gorm:"type:varchar(120);not null;default:''" json:"department"`
	TokenHash   string       `gorm:"type:varchar(64);not null;uniqueIndex" json:"-"`
	Status      string       `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	InvitedBy   uuid.UUID    `gorm:"type:uuid;not null" json:"invited_by"`
	ExpiresAt   time.Time    `json:"expires_at"`
	AcceptedAt  *time.Time   `json:"accepted_at,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

func (Invitation) TableName() string { return "staff_invitations" }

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
