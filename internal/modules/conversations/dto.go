package conversations

import (
	"time"

	"github.com/google/uuid"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/customers"
)

type ConversationFilter struct {
	Status string
	Search string
	Limit  int
	Offset int
}

type SendMessageDTO struct {
	Text          string         `json:"text"`
	MessageType   string         `json:"message_type,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	AttachmentIDs []string       `json:"attachment_ids,omitempty"`
	ProductID     string         `json:"product_id,omitempty"`
	ClientID      string         `json:"client_id,omitempty"`
	MediaType     string         `json:"media_type,omitempty"`
	MediaURL      string         `json:"media_url,omitempty"`
}

type CreateConversationDTO struct {
	CustomerID string `json:"customer_id,omitempty"`
}

type CreateAccessGrantDTO struct {
	ExpiresInHours      int   `json:"expires_in_hours"`
	AllowReplies        *bool `json:"allow_replies"`
	AllowUploads        *bool `json:"allow_uploads"`
	RequireVerification bool  `json:"require_verification"`
}

type AccessGrantView struct {
	ID                  uuid.UUID  `json:"id"`
	ConversationID      uuid.UUID  `json:"conversation_id"`
	URL                 string     `json:"url,omitempty"`
	ExpiresAt           time.Time  `json:"expires_at"`
	RevokedAt           *time.Time `json:"revoked_at,omitempty"`
	AllowReplies        bool       `json:"allow_replies"`
	AllowUploads        bool       `json:"allow_uploads"`
	RequireVerification bool       `json:"require_verification"`
	Revoked             bool       `json:"revoked"`
	VerificationCode    string     `json:"verification_code,omitempty"`
	LastUsedAt          *time.Time `json:"last_used_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
}

type SessionExchangeDTO struct {
	Token            string `json:"token"`
	VerificationCode string `json:"verification_code,omitempty"`
}

type PublicMessage struct {
	ID          uuid.UUID                `json:"id"`
	SenderRole  SenderRole               `json:"sender_role"`
	MessageType MessageType              `json:"message_type"`
	Text        string                   `json:"text"`
	Metadata    map[string]any           `json:"metadata"`
	Attachments []ConversationAttachment `json:"attachments,omitempty"`
	Status      string                   `json:"status"`
	ClientID    string                   `json:"client_id,omitempty"`
	CreatedAt   time.Time                `json:"created_at"`
}

type PublicSessionResponse struct {
	SessionID          uuid.UUID       `json:"session_id"`
	ExpiresAt          time.Time       `json:"expires_at"`
	Business           PublicBusiness  `json:"business"`
	ConversationID     uuid.UUID       `json:"conversation_id"`
	CustomerName       string          `json:"customer_name"`
	AllowReplies       bool            `json:"allow_replies"`
	AllowUploads       bool            `json:"allow_uploads"`
	Messages           []PublicMessage `json:"messages"`
	UnreadCount        int             `json:"unread_count"`
	CustomerLastReadAt *time.Time      `json:"customer_last_read_at,omitempty"`
	MerchantLastReadAt *time.Time      `json:"merchant_last_read_at,omitempty"`
	HasMore            bool            `json:"has_more"`
}

type PublicMessagesResponse struct {
	Items   []PublicMessage `json:"items"`
	HasMore bool            `json:"has_more"`
}

type UpdateConversationStatusDTO struct {
	Status         ConversationStatus `json:"status"`
	HandoverReason string             `json:"handover_reason,omitempty"`
}

type ConversationCounts struct {
	All        int64 `json:"all"`
	NeedsHuman int64 `json:"needs_human"`
	Assistant  int64 `json:"assistant"`
	You        int64 `json:"you"`
}

type ConversationListItem struct {
	ID                  uuid.UUID           `json:"id"`
	BusinessID          uuid.UUID           `json:"business_id"`
	CustomerID          *uuid.UUID          `json:"customer_id,omitempty"`
	Customer            *customers.Customer `json:"customer,omitempty"`
	Channel             string              `json:"channel"`
	ChannelConnectionID *uuid.UUID          `json:"channel_connection_id,omitempty"`
	Status              ConversationStatus  `json:"status"`
	HandoverReason      string              `json:"handover_reason,omitempty"`
	DraftOrder          models.JSONB        `json:"draft_order,omitempty"`
	ActiveOrderID       *uuid.UUID          `json:"active_order_id,omitempty"`
	LastMessageText     string              `json:"last_message_text"`
	LastMessageAt       time.Time           `json:"last_message_at"`
	UnreadCount         int                 `json:"unread_count"`
	CustomerOnline      bool                `json:"customer_online"`
	CustomerLastReadAt  *time.Time          `json:"customer_last_read_at,omitempty"`
	MerchantLastReadAt  *time.Time          `json:"merchant_last_read_at,omitempty"`
	CreatedAt           time.Time           `json:"created_at"`
	UpdatedAt           time.Time           `json:"updated_at"`
}

type PublicStoreResponse struct {
	Business PublicBusiness  `json:"business"`
	Products []PublicProduct `json:"products"`
}

type PublicProductResponse struct {
	Business PublicBusiness `json:"business"`
	Product  PublicProduct  `json:"product"`
}

type ConversationListResponse struct {
	Items  []ConversationListItem `json:"items"`
	Total  int64                  `json:"total"`
	Counts ConversationCounts     `json:"counts"`
	Limit  int                    `json:"limit"`
	Offset int                    `json:"offset"`
}
