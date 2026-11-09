package models

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type AuthEmailChallenge struct {
	ID         uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"-"`
	UserID     uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex:auth_email_challenges_user_purpose_unique,priority:1" json:"-"`
	Purpose    string     `gorm:"type:varchar(32);not null;uniqueIndex:auth_email_challenges_user_purpose_unique,priority:2" json:"-"`
	CodeHash   string     `gorm:"type:char(64);not null" json:"-"`
	ExpiresAt  time.Time  `gorm:"not null;index" json:"-"`
	Attempts   int        `gorm:"not null;default:0" json:"-"`
	ConsumedAt *time.Time `gorm:"type:timestamptz" json:"-"`
	CreatedAt  time.Time  `gorm:"not null;default:now()" json:"-"`
	UpdatedAt  time.Time  `gorm:"not null;default:now()" json:"-"`
}

type User struct {
	ID                  uuid.UUID        `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	FirstName           string           `gorm:"type:varchar(100);not null" json:"first_name"`
	LastName            string           `gorm:"type:varchar(100);not null" json:"last_name"`
	Email               string           `gorm:"type:varchar(320);not null;uniqueIndex:idx_users_email_unique" json:"email"`
	PasswordHash        *string          `gorm:"type:text" json:"-"`
	GoogleSubject       *string          `gorm:"type:varchar(255);uniqueIndex:idx_users_google_subject" json:"-"`
	Phone               string           `gorm:"type:varchar(32);not null;default:''" json:"phone"`
	EmailVerifiedAt     *time.Time       `gorm:"type:timestamptz" json:"email_verified_at,omitempty"`
	BusinessMemberships []BusinessMember `gorm:"foreignKey:UserID" json:"-"`
	CreatedAt           time.Time        `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt           time.Time        `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt           gorm.DeletedAt   `gorm:"index" json:"-"`
}

func (u *User) BeforeSave(tx *gorm.DB) error {
	if tx != nil && tx.Statement != nil {
		if updates, ok := tx.Statement.Dest.(map[string]interface{}); ok {
			emailKey := "Email"
			email, hasEmail := updates[emailKey]
			if !hasEmail {
				emailKey = "email"
				email, hasEmail = updates[emailKey]
			}
			if !hasEmail {
				return nil
			}
			value, ok := email.(string)
			if !ok {
				return fmt.Errorf("email must be a string")
			}
			value = strings.ToLower(strings.TrimSpace(value))
			if value == "" {
				return fmt.Errorf("email is required")
			}
			updates[emailKey] = value
			return nil
		}
	}

	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	if u.Email == "" {
		return fmt.Errorf("email is required")
	}
	return nil
}

type BusinessStatus string

const (
	BusinessStatusActive    BusinessStatus = "active"
	BusinessStatusSuspended BusinessStatus = "suspended"
	BusinessStatusClosed    BusinessStatus = "closed"
)

type Business struct {
	ID           uuid.UUID        `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	Name         string           `gorm:"type:varchar(200);not null" json:"name"`
	Description  string           `gorm:"type:text;not null;default:''" json:"description"`
	BusinessType string           `gorm:"type:varchar(100);not null" json:"business_type"`
	Country      string           `gorm:"type:varchar(2);not null" json:"country"`
	Currency     string           `gorm:"type:varchar(3);not null" json:"currency"`
	Metadata     JSONB            `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	Status       BusinessStatus   `gorm:"type:varchar(20);not null;default:active;index" json:"status"`
	Memberships  []BusinessMember `gorm:"foreignKey:BusinessID" json:"-"`
	CreatedAt    time.Time        `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt    time.Time        `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt    gorm.DeletedAt   `gorm:"index" json:"-"`
}

type BusinessRole string

const (
	BusinessRoleOwner   BusinessRole = "owner"
	BusinessRoleAdmin   BusinessRole = "admin"
	BusinessRoleManager BusinessRole = "manager"
	BusinessRoleStaff   BusinessRole = "staff"
)

type MembershipStatus string

const (
	MembershipStatusInvited   MembershipStatus = "invited"
	MembershipStatusActive    MembershipStatus = "active"
	MembershipStatusSuspended MembershipStatus = "suspended"
	MembershipStatusRemoved   MembershipStatus = "removed"
)

type BusinessMember struct {
	ID         uuid.UUID        `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	UserID     uuid.UUID        `gorm:"type:uuid;not null;uniqueIndex:business_members_user_business_unique,priority:1;index" json:"user_id"`
	BusinessID uuid.UUID        `gorm:"type:uuid;not null;uniqueIndex:business_members_user_business_unique,priority:2;index" json:"business_id"`
	Role       BusinessRole     `gorm:"type:varchar(20);not null" json:"role"`
	Status     MembershipStatus `gorm:"type:varchar(20);not null;default:invited" json:"status"`
	JoinedAt   *time.Time       `gorm:"type:timestamptz" json:"joined_at,omitempty"`
	User       User             `gorm:"foreignKey:UserID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	Business   Business         `gorm:"foreignKey:BusinessID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	CreatedAt  time.Time        `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt  time.Time        `gorm:"not null;default:now()" json:"updated_at"`
}

type AuthSession struct {
	ID               uuid.UUID  `gorm:"type:uuid;primaryKey" json:"-"`
	UserID           uuid.UUID  `gorm:"type:uuid;not null;index" json:"-"`
	RefreshTokenHash string     `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	ExpiresAt        time.Time  `gorm:"not null;index" json:"-"`
	RevokedAt        *time.Time `gorm:"type:timestamptz;index" json:"-"`
	CreatedAt        time.Time  `gorm:"not null;default:now()" json:"-"`
	UpdatedAt        time.Time  `gorm:"not null;default:now()" json:"-"`
}
