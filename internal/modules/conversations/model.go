package conversations

import (
	"time"

	"github.com/google/uuid"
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
)

type Conversation struct {
	ID                  uuid.UUID          `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	BusinessID          uuid.UUID          `gorm:"type:uuid;not null;index" json:"business_id"`
	CustomerID          *uuid.UUID         `gorm:"type:uuid;index" json:"customer_id,omitempty"`
	Channel             string             `gorm:"type:varchar(32);not null;default:'whatsapp'" json:"channel"`
	ChannelConnectionID *uuid.UUID         `gorm:"type:uuid;index" json:"channel_connection_id,omitempty"`
	Status              ConversationStatus `gorm:"type:varchar(32);not null;default:'assistant'" json:"status"`
	HandoverReason      string             `gorm:"type:text;not null;default:''" json:"handover_reason,omitempty"`
	LastMessageText     string             `gorm:"type:text;not null;default:''" json:"last_message_text"`
	LastMessageAt       time.Time          `gorm:"not null;default:now()" json:"last_message_at"`
	UnreadCount         int                `gorm:"not null;default:0" json:"unread_count"`
	CreatedAt           time.Time          `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt           time.Time          `gorm:"not null;default:now()" json:"updated_at"`

	Customer *customers.Customer   `gorm:"foreignKey:CustomerID" json:"customer,omitempty"`
	Messages []ConversationMessage `gorm:"foreignKey:ConversationID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"messages,omitempty"`
}

type ConversationMessage struct {
	ID                uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	ConversationID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"conversation_id"`
	BusinessID        uuid.UUID  `gorm:"type:uuid;not null;index" json:"business_id"`
	SenderRole        SenderRole `gorm:"type:varchar(32);not null" json:"sender_role"`
	SenderID          string     `gorm:"type:varchar(128);not null;default:''" json:"sender_id,omitempty"`
	Text              string     `gorm:"type:text;not null;default:''" json:"text"`
	MediaType         string     `gorm:"type:varchar(64);not null;default:''" json:"media_type,omitempty"`
	MediaURL          string     `gorm:"type:text;not null;default:''" json:"media_url,omitempty"`
	ProviderMessageID string     `gorm:"type:varchar(128);not null;default:''" json:"provider_message_id,omitempty"`
	Status            string     `gorm:"type:varchar(32);not null;default:'sent'" json:"status"`
	CreatedAt         time.Time  `gorm:"not null;default:now()" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"not null;default:now()" json:"updated_at"`
}

