package conversations

import (
	"time"

	"github.com/google/uuid"
	"github.com/kuipid01/bizup/internal/modules/customers"
)

type ConversationFilter struct {
	Status string
	Search string
	Limit  int
	Offset int
}

type SendMessageDTO struct {
	Text      string `json:"text"`
	MediaType string `json:"media_type,omitempty"`
	MediaURL  string `json:"media_url,omitempty"`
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
	LastMessageText     string              `json:"last_message_text"`
	LastMessageAt       time.Time           `json:"last_message_at"`
	UnreadCount         int                 `json:"unread_count"`
	CreatedAt           time.Time           `json:"created_at"`
	UpdatedAt           time.Time           `json:"updated_at"`
}

type ConversationListResponse struct {
	Items  []ConversationListItem `json:"items"`
	Total  int64                  `json:"total"`
	Counts ConversationCounts     `json:"counts"`
	Limit  int                    `json:"limit"`
	Offset int                    `json:"offset"`
}

