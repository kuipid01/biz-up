package whatsapp

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
)

type ConnectTwilioRequest struct {
	BusinessID     uuid.UUID      `json:"business_id"`
	AccountSID     string         `json:"account_sid"`
	AuthToken      string         `json:"auth_token"`
	PhoneNumber    string         `json:"phone_number"`
	DisplayName    string         `json:"display_name,omitempty"`
	IsSandbox      bool           `json:"is_sandbox,omitempty"`
	WebhookBaseURL string         `json:"webhook_base_url,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

type ConnectTwilioResponse struct {
	ConnectionID uuid.UUID `json:"connection_id"`
	BusinessID   uuid.UUID `json:"business_id"`
	Provider     string    `json:"provider"`
	PhoneNumber  string    `json:"phone_number"`
	AccountSID   string    `json:"account_sid"`
	WebhookURL   string    `json:"webhook_url"`
	Status       string    `json:"status"`
	IsSandbox    bool      `json:"is_sandbox"`
	SetupGuide   string    `json:"setup_guide"`
}

type TwilioStatusResponse struct {
	IsConnected  bool       `json:"is_connected"`
	ConnectionID *uuid.UUID `json:"connection_id,omitempty"`
	PhoneNumber  string     `json:"phone_number,omitempty"`
	AccountSID   string     `json:"account_sid,omitempty"`
	WebhookURL   string     `json:"webhook_url,omitempty"`
	Status       string     `json:"status,omitempty"`
	IsSandbox    bool       `json:"is_sandbox,omitempty"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
}

type TestTwilioRequest struct {
	Recipient string `json:"recipient"`
}

type SendMessageRequest struct {
	ConnectionID uuid.UUID `json:"connection_id"`
	Recipient    string    `json:"recipient"`
	Text         string    `json:"text,omitempty"`
	MediaURL     string    `json:"media_url,omitempty"`
	MediaType    string    `json:"media_type,omitempty"`
	Caption      string    `json:"caption,omitempty"`
	// Template fields are used when the 24 hour service window is closed and
	// Meta only allows an approved template.
	TemplateName     string   `json:"template_name,omitempty"`
	TemplateLanguage string   `json:"template_language,omitempty"`
	TemplateParams   []string `json:"template_params,omitempty"`
	// MessageCategory is the WhatsApp pricing category: marketing, utility,
	// authentication or service. Template sends default to utility.
	MessageCategory string `json:"message_category,omitempty"`
	// Interactive sends reply buttons or a list. It is Cloud API only and is
	// subject to the same 24 hour service window as free-form text.
	Interactive *meta.InteractiveMessage `json:"interactive,omitempty"`
}

type NormalizedInboundMessage struct {
	ConnectionID      uuid.UUID       `json:"connection_id"`
	BusinessID        uuid.UUID       `json:"business_id"`
	ProviderMessageID string          `json:"provider_message_id"`
	ProviderMediaID   string          `json:"provider_media_id,omitempty"`
	CustomerID        *uuid.UUID      `json:"customer_id,omitempty"`
	From              string          `json:"from"`
	To                string          `json:"to"`
	Text              string          `json:"text,omitempty"`
	MediaType         string          `json:"media_type,omitempty"`
	MediaURL          string          `json:"media_url,omitempty"`
	MIMEType          string          `json:"mime_type,omitempty"`
	Filename          string          `json:"filename,omitempty"`
	Caption           string          `json:"caption,omitempty"`
	DurationSeconds   int64           `json:"duration_seconds,omitempty"`
	VoiceNote         bool            `json:"voice_note,omitempty"`
	Direction         string          `json:"direction"`
	ReceivedAt        time.Time       `json:"received_at"`
	RawPayload        json.RawMessage `json:"raw_payload"`
}

type ProvisionManagedRequest struct {
	DisplayName string `json:"display_name,omitempty"`
}

type ProvisionManagedResponse struct {
	ConnectionID uuid.UUID `json:"connection_id"`
	BusinessID   uuid.UUID `json:"business_id"`
	Provider     string    `json:"provider"`
	PhoneNumber  string    `json:"phone_number"`
	StoreLink    string    `json:"store_link"`
	QRCodeURL    string    `json:"qr_code_url,omitempty"`
	Status       string    `json:"status"`
}
