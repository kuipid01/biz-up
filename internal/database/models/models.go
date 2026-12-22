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
	Email               string           `gorm:"type:varchar(320);not null;index" json:"email"`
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
	// BusinessStatusPendingDeletion blocks normal workspace access while the
	// seven-day recovery period for a voluntary deletion request is running.
	BusinessStatusPendingDeletion BusinessStatus = "pending_deletion"
)

type Business struct {
	ID                       uuid.UUID      `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	Name                     string         `gorm:"type:varchar(200);not null" json:"name"`
	Description              string         `gorm:"type:text;not null;default:''" json:"description"`
	BusinessType             string         `gorm:"type:varchar(100);not null" json:"business_type"`
	Country                  string         `gorm:"type:varchar(2);not null" json:"country"`
	Currency                 string         `gorm:"type:varchar(3);not null" json:"currency"`
	Metadata                 JSONB          `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	DefaultLowStockThreshold int            `gorm:"column:default_low_stock_threshold;not null;default:0" json:"default_low_stock_threshold"`
	Status                   BusinessStatus `gorm:"type:varchar(20);not null;default:active;index" json:"status"`
	// Voluntary deletion recovery window. A workspace with status
	// pending_deletion is scheduled for final deletion at DeletionScheduledFor.
	DeletionRequestedAt  *time.Time `gorm:"type:timestamptz" json:"deletion_requested_at,omitempty"`
	DeletionScheduledFor *time.Time `gorm:"type:timestamptz;index" json:"deletion_scheduled_for,omitempty"`
	DeletionRequestedBy  *uuid.UUID `gorm:"type:uuid" json:"-"`
	// DeletionDisabledChannels stores channel connection IDs disabled when the
	// workspace entered pending_deletion, so recovery can restore only those
	// whose stored credentials are still valid.
	DeletionDisabledChannels JSONB            `gorm:"type:jsonb;not null;default:'[]'" json:"-"`
	Memberships              []BusinessMember `gorm:"foreignKey:BusinessID" json:"-"`
	CreatedAt                time.Time        `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt                time.Time        `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt                gorm.DeletedAt   `gorm:"index" json:"-"`
}

type BusinessRole string

const (
	BusinessRoleOwner     BusinessRole = "owner"
	BusinessRoleAdmin     BusinessRole = "admin"
	BusinessRoleManager   BusinessRole = "manager"
	BusinessRoleSales     BusinessRole = "sales"
	BusinessRoleSupport   BusinessRole = "support"
	BusinessRoleCatalogue BusinessRole = "catalogue"
	BusinessRoleFinance   BusinessRole = "finance"
	BusinessRoleStaff     BusinessRole = "staff"
)

type MembershipStatus string

const (
	MembershipStatusInvited   MembershipStatus = "invited"
	MembershipStatusActive    MembershipStatus = "active"
	MembershipStatusSuspended MembershipStatus = "suspended"
	MembershipStatusRemoved   MembershipStatus = "removed"
)

type BusinessMember struct {
	ID          uuid.UUID        `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	UserID      uuid.UUID        `gorm:"type:uuid;not null;uniqueIndex:business_members_user_business_unique,priority:1;index" json:"user_id"`
	BusinessID  uuid.UUID        `gorm:"type:uuid;not null;uniqueIndex:business_members_user_business_unique,priority:2;index" json:"business_id"`
	Role        BusinessRole     `gorm:"type:varchar(20);not null" json:"role"`
	Status      MembershipStatus `gorm:"type:varchar(20);not null;default:invited" json:"status"`
	Permissions JSONB            `gorm:"type:jsonb;not null;default:'[]'" json:"permissions"`
	JobTitle    string           `gorm:"type:varchar(120);not null;default:''" json:"job_title"`
	Department  string           `gorm:"type:varchar(120);not null;default:''" json:"department"`
	JoinedAt    *time.Time       `gorm:"type:timestamptz" json:"joined_at,omitempty"`
	InvitedBy   *uuid.UUID       `gorm:"type:uuid" json:"invited_by,omitempty"`
	LastUsedAt  *time.Time       `gorm:"type:timestamptz" json:"last_used_at,omitempty"`
	User        User             `gorm:"foreignKey:UserID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	Business    Business         `gorm:"foreignKey:BusinessID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	CreatedAt   time.Time        `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt   time.Time        `gorm:"not null;default:now()" json:"updated_at"`
}

type InvitationStatus string

const (
	InvitationStatusPending  InvitationStatus = "pending"
	InvitationStatusAccepted InvitationStatus = "accepted"
	InvitationStatusRevoked  InvitationStatus = "revoked"
	InvitationStatusExpired  InvitationStatus = "expired"
)

type BusinessInvitation struct {
	ID          uuid.UUID        `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID  uuid.UUID        `gorm:"type:uuid;not null;index" json:"business_id"`
	UserID      uuid.UUID        `gorm:"type:uuid;not null;index" json:"user_id"`
	TokenHash   string           `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	Role        BusinessRole     `gorm:"type:varchar(20);not null" json:"role"`
	Permissions JSONB            `gorm:"type:jsonb;not null;default:'[]'" json:"permissions"`
	Status      InvitationStatus `gorm:"type:varchar(20);not null;default:pending" json:"status"`
	ExpiresAt   time.Time        `gorm:"not null;index" json:"expires_at"`
	InvitedBy   uuid.UUID        `gorm:"type:uuid;not null" json:"invited_by"`
	AcceptedAt  *time.Time       `gorm:"type:timestamptz" json:"accepted_at,omitempty"`
	CreatedAt   time.Time        `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt   time.Time        `gorm:"not null;default:now()" json:"updated_at"`
}

func (BusinessInvitation) TableName() string { return "business_invitations" }

type AuditEvent struct {
	ID           uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	ActorUserID  *uuid.UUID `gorm:"type:uuid" json:"actor_user_id,omitempty"`
	TargetUserID *uuid.UUID `gorm:"type:uuid" json:"target_user_id,omitempty"`
	Action       string     `gorm:"type:varchar(80);not null" json:"action"`
	Metadata     JSONB      `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	CreatedAt    time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (AuditEvent) TableName() string { return "audit_events" }

type ChannelType string

const (
	ChannelTypeWhatsApp ChannelType = "whatsapp"
	ChannelTypeTelegram ChannelType = "telegram"
)

type ChannelConnectionStatus string

const (
	ChannelConnectionStatusPending   ChannelConnectionStatus = "pending"
	ChannelConnectionStatusConnected ChannelConnectionStatus = "connected"
	ChannelConnectionStatusDisabled  ChannelConnectionStatus = "disabled"
	ChannelConnectionStatusFailed    ChannelConnectionStatus = "failed"
)

type ChannelConnection struct {
	ID                uuid.UUID               `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID        uuid.UUID               `gorm:"type:uuid;not null;index" json:"business_id"`
	ChannelType       ChannelType             `gorm:"type:varchar(32);not null;index" json:"channel_type"`
	Provider          string                  `gorm:"type:varchar(64);not null;index" json:"provider"`
	PhoneNumber       string                  `gorm:"type:varchar(32);not null" json:"phone_number"`
	PhoneNumberID     string                  `gorm:"type:varchar(128);not null;default:''" json:"phone_number_id"`
	BusinessAccountID string                  `gorm:"type:varchar(128);not null;default:''" json:"business_account_id"`
	WebhookURL        string                  `gorm:"type:text;not null;default:''" json:"webhook_url"`
	DisplayName       string                  `gorm:"type:varchar(200);not null;default:''" json:"display_name"`
	Metadata          JSONB                   `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	Status            ChannelConnectionStatus `gorm:"type:varchar(20);not null;default:'pending';index" json:"status"`
	CreatedAt         time.Time               `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time               `gorm:"not null;default:now()" json:"updated_at"`
	DeletedAt         gorm.DeletedAt          `gorm:"index" json:"-"`
}

type ChannelCredentialType string

const (
	ChannelCredentialTypeAccessToken   ChannelCredentialType = "access_token"
	ChannelCredentialTypeWebhookSecret ChannelCredentialType = "webhook_secret"
	ChannelCredentialTypeAPIKey        ChannelCredentialType = "api_key"
	// ChannelCredentialTypeMetaUserID stores the app-scoped Facebook user ID
	// returned by Embedded Signup so Meta data deletion requests can be tied
	// back to the connection they belong to.
	ChannelCredentialTypeMetaUserID ChannelCredentialType = "meta_user_id"
)

type ChannelCredential struct {
	ID             uuid.UUID             `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ConnectionID   uuid.UUID             `gorm:"type:uuid;not null;index" json:"connection_id"`
	CredentialType ChannelCredentialType `gorm:"type:varchar(32);not null;index" json:"credential_type"`
	ValueEncrypted string                `gorm:"type:text;not null" json:"-"`
	Last4          string                `gorm:"type:varchar(8);not null;default:''" json:"last4,omitempty"`
	ExpiresAt      *time.Time            `gorm:"type:timestamptz" json:"expires_at,omitempty"`
	CreatedAt      time.Time             `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt      time.Time             `gorm:"not null;default:now()" json:"updated_at"`
}

type ChannelWebhookEventStatus string

const (
	ChannelWebhookEventStatusQueued    ChannelWebhookEventStatus = "queued"
	ChannelWebhookEventStatusProcessed ChannelWebhookEventStatus = "processed"
	ChannelWebhookEventStatusFailed    ChannelWebhookEventStatus = "failed"
)

type ChannelWebhookEvent struct {
	ID                uuid.UUID                 `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ConnectionID      uuid.UUID                 `gorm:"type:uuid;not null;index;uniqueIndex:uq_channel_webhook_event" json:"connection_id"`
	Provider          string                    `gorm:"type:varchar(64);not null;index" json:"provider"`
	ProviderEventType string                    `gorm:"type:varchar(64);not null;index" json:"provider_event_type"`
	ProviderMessageID string                    `gorm:"type:varchar(128);not null;uniqueIndex:uq_channel_webhook_event" json:"provider_message_id"`
	SignatureValid    bool                      `gorm:"not null;default:true" json:"signature_valid"`
	Status            ChannelWebhookEventStatus `gorm:"type:varchar(32);not null;default:'queued';index" json:"status"`
	RawPayload        JSONB                     `gorm:"type:jsonb;not null" json:"raw_payload"`
	CreatedAt         time.Time                 `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time                 `gorm:"not null;default:now()" json:"updated_at"`
}

type ChannelMessageDirection string

const (
	ChannelMessageDirectionInbound  ChannelMessageDirection = "inbound"
	ChannelMessageDirectionOutbound ChannelMessageDirection = "outbound"
)

type ChannelMessageDeliveryStatus string

const (
	ChannelMessageDeliveryStatusQueued    ChannelMessageDeliveryStatus = "queued"
	ChannelMessageDeliveryStatusSent      ChannelMessageDeliveryStatus = "sent"
	ChannelMessageDeliveryStatusDelivered ChannelMessageDeliveryStatus = "delivered"
	ChannelMessageDeliveryStatusRead      ChannelMessageDeliveryStatus = "read"
	ChannelMessageDeliveryStatusFailed    ChannelMessageDeliveryStatus = "failed"
)

type ChannelMessageDelivery struct {
	ID                uuid.UUID                    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ConnectionID      uuid.UUID                    `gorm:"type:uuid;not null;index" json:"connection_id"`
	BusinessID        uuid.UUID                    `gorm:"type:uuid;not null;index" json:"business_id"`
	Direction         ChannelMessageDirection      `gorm:"type:varchar(16);not null;index" json:"direction"`
	Recipient         string                       `gorm:"type:varchar(64);not null" json:"recipient"`
	Text              string                       `gorm:"type:text;not null;default:''" json:"text,omitempty"`
	MediaType         string                       `gorm:"type:varchar(32);not null;default:''" json:"media_type,omitempty"`
	MediaURL          string                       `gorm:"type:text;not null;default:''" json:"media_url,omitempty"`
	Caption           string                       `gorm:"type:text;not null;default:''" json:"caption,omitempty"`
	ProviderMessageID string                       `gorm:"type:varchar(128);not null;index" json:"provider_message_id"`
	MessageCategory   string                       `gorm:"type:varchar(24);not null;default:'service'" json:"message_category"`
	Status            ChannelMessageDeliveryStatus `gorm:"type:varchar(20);not null;default:'queued';index" json:"status"`
	LastError         string                       `gorm:"type:text;not null;default:''" json:"last_error,omitempty"`
	CreatedAt         time.Time                    `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time                    `gorm:"not null;default:now()" json:"updated_at"`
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

// MetaDataDeletionRequest records one verified Meta data deletion callback.
// The provider user ID is stored only as a one-way hash. The raw signed
// request is never stored. ConfirmationCode is the public status lookup key
// returned to Meta; it identifies the request, not the person.
type MetaDataDeletionRequest struct {
	ID                     uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ProviderUserHash       string     `gorm:"type:char(64);not null;index" json:"-"`
	ProviderUserCiphertext string     `gorm:"type:text;not null;default:''" json:"-"`
	ConfirmationCode       string     `gorm:"type:varchar(64);not null;uniqueIndex" json:"confirmation_code"`
	Status                 string     `gorm:"type:varchar(32);not null;default:'received';index" json:"status"`
	ConnectionsFound       int        `gorm:"not null;default:0" json:"connections_found"`
	ConnectionsDeleted     int        `gorm:"not null;default:0" json:"connections_deleted"`
	Attempts               int        `gorm:"not null;default:0" json:"-"`
	LastError              string     `gorm:"type:text;not null;default:''" json:"-"`
	NextAttemptAt          *time.Time `gorm:"type:timestamptz" json:"-"`
	ProcessedAt            *time.Time `gorm:"type:timestamptz" json:"-"`
	CreatedAt              time.Time  `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt              time.Time  `gorm:"not null;default:now()" json:"updated_at"`
}

func (MetaDataDeletionRequest) TableName() string { return "meta_data_deletion_requests" }

// WorkspaceExport records one asynchronous workspace export job. The file is
// stored under a generated path and never exposed to clients directly.
type WorkspaceExport struct {
	ID           uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	RequestedBy  *uuid.UUID `gorm:"type:uuid" json:"-"`
	Status       string     `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	Format       string     `gorm:"type:varchar(10);not null;default:'zip'" json:"format"`
	FilePath     string     `gorm:"type:text;not null;default:''" json:"-"`
	FileSize     int64      `gorm:"not null;default:0" json:"file_size"`
	Error        string     `gorm:"type:text;not null;default:''" json:"-"`
	ExpiresAt    *time.Time `gorm:"type:timestamptz" json:"expires_at,omitempty"`
	CompletedAt  *time.Time `gorm:"type:timestamptz" json:"completed_at,omitempty"`
	DownloadedAt *time.Time `gorm:"type:timestamptz" json:"downloaded_at,omitempty"`
	CreatedAt    time.Time  `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt    time.Time  `gorm:"not null;default:now()" json:"updated_at"`
}

func (WorkspaceExport) TableName() string { return "workspace_exports" }

// DataLifecycleEvent is the append-only audit trail for deletion, recovery
// and export activity. It carries no secrets or raw personal data.
type DataLifecycleEvent struct {
	ID          uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID  *uuid.UUID `gorm:"type:uuid;index" json:"business_id,omitempty"`
	ActorUserID *uuid.UUID `gorm:"type:uuid" json:"actor_user_id,omitempty"`
	ActorType   string     `gorm:"type:varchar(20);not null;default:'system'" json:"actor_type"`
	EventType   string     `gorm:"type:varchar(60);not null" json:"event_type"`
	TargetType  string     `gorm:"type:varchar(40);not null;default:''" json:"target_type"`
	TargetID    string     `gorm:"type:varchar(80);not null;default:''" json:"target_id"`
	Metadata    JSONB      `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	CreatedAt   time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

func (DataLifecycleEvent) TableName() string { return "data_lifecycle_events" }

// MediaCleanupJob is the durable queue for removing external media objects
// after workspace purge or customer deletion.
type MediaCleanupJob struct {
	ID            uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID    *uuid.UUID `gorm:"type:uuid" json:"business_id,omitempty"`
	CustomerID    *uuid.UUID `gorm:"type:uuid" json:"customer_id,omitempty"`
	URLs          JSONB      `gorm:"type:jsonb;not null;default:'[]'" json:"urls"`
	Status        string     `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	Attempts      int        `gorm:"not null;default:0" json:"attempts"`
	LastError     string     `gorm:"type:text;not null;default:''" json:"-"`
	NextAttemptAt time.Time  `gorm:"type:timestamptz;not null;default:now()" json:"next_attempt_at"`
	CreatedAt     time.Time  `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt     time.Time  `gorm:"not null;default:now()" json:"updated_at"`
}

func (MediaCleanupJob) TableName() string { return "media_cleanup_jobs" }
