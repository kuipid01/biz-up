package conversations

import (
	"time"

	"github.com/google/uuid"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
)

type ConversationStatus string

const (
	ConversationStatusNeedsHuman ConversationStatus = "needs_human"
	ConversationStatusAssistant  ConversationStatus = "assistant"
	ConversationStatusYou        ConversationStatus = "you"
	ConversationStatusClosed     ConversationStatus = "closed"
)

type SenderRole string

const (
	SenderRoleCustomer  SenderRole = "customer"
	SenderRoleAssistant SenderRole = "assistant"
	SenderRoleYou       SenderRole = "you"
	SenderRoleSystem    SenderRole = "system"
)

type MessageType string

const (
	MessageTypeText             MessageType = "TEXT"
	MessageTypeImage            MessageType = "IMAGE"
	MessageTypeImageGallery     MessageType = "IMAGE_GALLERY"
	MessageTypeProduct          MessageType = "PRODUCT"
	MessageTypeLink             MessageType = "LINK"
	MessageTypeConversationLink MessageType = "CONVERSATION_LINK"
	MessageTypeSystem           MessageType = "SYSTEM"
	MessageTypeAudio            MessageType = "AUDIO"
	MessageTypeVideo            MessageType = "VIDEO"
	MessageTypeDocument         MessageType = "DOCUMENT"
	MessageTypeSticker          MessageType = "STICKER"
)

type Conversation struct {
	ID                  uuid.UUID          `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID          uuid.UUID          `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID          *uuid.UUID         `gorm:"type:uuid;index" json:"customer_id,omitempty"`
	Channel             string             `gorm:"type:varchar(32);not null;default:'whatsapp'" json:"channel"`
	ChannelConnectionID *uuid.UUID         `gorm:"type:uuid;index" json:"channel_connection_id,omitempty"`
	Status              ConversationStatus `gorm:"type:varchar(32);not null;default:'assistant'" json:"status"`
	HandoverReason      string             `gorm:"type:text;not null;default:''" json:"handover_reason,omitempty"`
	DraftOrder          models.JSONB       `gorm:"type:jsonb;not null;default:'{}'" json:"draft_order,omitempty"`
	ActiveOrderID       *uuid.UUID         `gorm:"type:uuid;index" json:"active_order_id,omitempty"`
	LastMessageText     string             `gorm:"type:text;not null;default:''" json:"last_message_text"`
	LastMessageAt       time.Time          `gorm:"not null;default:now()" json:"last_message_at"`
	// RollingConversationSummary stores compact conversational context that is
	// not already represented by structured business state. It is JSON.
	ConversationSummary models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"conversation_summary,omitempty"`
	// SummarizedUpToMessageID is the watermark for incremental summarization.
	SummarizedUpToMessageID *uuid.UUID `gorm:"type:uuid" json:"summarized_up_to_message_id,omitempty"`
	SummarizedAt            *time.Time `gorm:"type:timestamptz" json:"summarized_at,omitempty"`
	UnreadCount         int                `gorm:"not null;default:0" json:"unread_count"`
	CustomerOnline      bool               `gorm:"-" json:"customer_online"`
	CustomerLastReadAt  *time.Time         `gorm:"type:timestamptz" json:"customer_last_read_at,omitempty"`
	MerchantLastReadAt  *time.Time         `gorm:"type:timestamptz" json:"merchant_last_read_at,omitempty"`
	CreatedAt           time.Time          `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt           time.Time          `gorm:"not null;default:now()" json:"updated_at"`

	Customer *customers.Customer   `gorm:"foreignKey:CustomerID" json:"customer,omitempty"`
	Messages []ConversationMessage `gorm:"foreignKey:ConversationID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"messages,omitempty"`
}

type ConversationMessage struct {
	ID                uuid.UUID                `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ConversationID    uuid.UUID                `gorm:"type:uuid;not null;index" json:"conversation_id"`
	BusinessID        uuid.UUID                `gorm:"type:uuid;not null;index" json:"business_id"`
	SenderRole        SenderRole               `gorm:"type:varchar(32);not null" json:"sender_role"`
	SenderID          string                   `gorm:"type:varchar(128);not null;default:''" json:"sender_id,omitempty"`
	Text              string                   `gorm:"type:text;not null;default:''" json:"text"`
	MessageType       MessageType              `gorm:"type:varchar(32);not null;default:'TEXT'" json:"message_type"`
	Metadata          models.JSONB             `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	ClientID          string                   `gorm:"type:varchar(128);not null;default:''" json:"client_id,omitempty"`
	MediaType         string                   `gorm:"type:varchar(64);not null;default:''" json:"media_type,omitempty"`
	MediaURL          string                   `gorm:"type:text;not null;default:''" json:"media_url,omitempty"`
	ProviderMessageID string                   `gorm:"type:varchar(128);not null;default:''" json:"provider_message_id,omitempty"`
	Status            string                   `gorm:"type:varchar(32);not null;default:'sent'" json:"status"`
	CreatedAt         time.Time                `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time                `gorm:"not null;default:now()" json:"updated_at"`
	Attachments       []ConversationAttachment `gorm:"foreignKey:MessageID" json:"attachments,omitempty"`
}

type ConversationAttachment struct {
	ID             uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ConversationID uuid.UUID  `gorm:"type:uuid;not null;index" json:"conversation_id"`
	BusinessID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	MessageID      *uuid.UUID `gorm:"type:uuid;index" json:"message_id,omitempty"`
	URL            string     `gorm:"type:text;not null" json:"url"`
	StorageKey     string     `gorm:"type:text;not null;default:''" json:"storage_key,omitempty"`
	MimeType       string     `gorm:"type:varchar(150);not null;default:''" json:"mime_type"`
	FileSize       int64      `gorm:"not null;default:0" json:"file_size"`
	UploadedByRole SenderRole `gorm:"type:varchar(32);not null;default:'you'" json:"uploaded_by_role"`
	CreatedAt      time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type ConversationAccessGrant struct {
	ID                  uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID          uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	ConversationID      uuid.UUID  `gorm:"type:uuid;not null;index" json:"conversation_id"`
	TokenHash           string     `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	VerificationHash    string     `gorm:"type:char(64);not null;default:''" json:"-"`
	AllowReplies        bool       `gorm:"not null;default:true" json:"allow_replies"`
	AllowUploads        bool       `gorm:"not null;default:true" json:"allow_uploads"`
	RequireVerification bool       `gorm:"not null;default:false" json:"require_verification"`
	CreatedByUserID     *uuid.UUID `gorm:"type:uuid" json:"created_by_user_id,omitempty"`
	ExpiresAt           time.Time  `gorm:"not null" json:"expires_at"`
	RevokedAt           *time.Time `gorm:"type:timestamptz" json:"revoked_at,omitempty"`
	LastUsedAt          *time.Time `gorm:"type:timestamptz" json:"last_used_at,omitempty"`
	CreatedAt           time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type ConversationSession struct {
	ID             uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	AccessGrantID  uuid.UUID  `gorm:"type:uuid;not null;index" json:"access_grant_id"`
	BusinessID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	ConversationID uuid.UUID  `gorm:"type:uuid;not null;index" json:"conversation_id"`
	TokenHash      string     `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	ExpiresAt      time.Time  `gorm:"not null" json:"expires_at"`
	RevokedAt      *time.Time `gorm:"type:timestamptz" json:"revoked_at,omitempty"`
	LastSeenAt     time.Time  `gorm:"not null;default:now()" json:"last_seen_at"`
	CreatedAt      time.Time  `gorm:"not null;default:now()" json:"created_at"`
}

type ConversationAuditEvent struct {
	ID             uuid.UUID    `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID     uuid.UUID    `gorm:"type:uuid;not null;index" json:"business_id"`
	ConversationID uuid.UUID    `gorm:"type:uuid;not null;index" json:"conversation_id"`
	ActorType      string       `gorm:"type:varchar(32);not null" json:"actor_type"`
	ActorID        string       `gorm:"type:varchar(128);not null;default:''" json:"actor_id"`
	Action         string       `gorm:"type:varchar(64);not null" json:"action"`
	Metadata       models.JSONB `gorm:"type:jsonb;not null;default:'{}'" json:"metadata"`
	CreatedAt      time.Time    `gorm:"not null;default:now()" json:"created_at"`
}

// ConversationSummary is the compact rolling summary of conversational context
// that is not already represented by structured business state. It must stay
// small and grounded in actual messages.
type ConversationSummary struct {
	Preferences      []string `json:"preferences,omitempty"`
	OpenRequests     []string `json:"open_requests,omitempty"`
	Commitments      []string `json:"commitments,omitempty"`
	Complaints       []string `json:"complaints,omitempty"`
	ConversationNotes []string `json:"conversation_notes,omitempty"`
}

// Public product and business projections used by shared product cards and the
// customer storefront. They deliberately exclude internal tenant data.
type PublicBusiness struct {
	ID           uuid.UUID `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	BusinessType string    `json:"business_type"`
	Country      string    `json:"country"`
	Currency     string    `json:"currency"`
}

type PublicProduct struct {
	ID          uuid.UUID `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Images      []string  `json:"images"`
	Status      string    `json:"status"`
	PriceMinor  int64     `json:"price_minor"`
	Currency    string    `json:"currency"`
	Available   bool      `json:"available"`
	CreatedAt   time.Time `json:"created_at"`
}
