package deliveries

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
)

// RiderButton is one tappable reply button. Title is what the rider sees and ID
// is what the server reads back, so a tap maps to exactly one action.
type RiderButton struct {
	ID    string
	Title string
}

// RiderMessenger sends the rider chat messages. It is an interface so tests and
// the sandbox run against a stub instead of Meta.
type RiderMessenger interface {
	// SendRiderMessage sends a short message with up to three reply buttons.
	// An empty button list sends plain text. It returns the provider message id
	// so delivery and read receipts can be matched to the send.
	SendRiderMessage(ctx context.Context, businessID uuid.UUID, phone, text string, buttons []RiderButton) (string, error)
	// SendRiderTemplate sends an approved template. Meta allows this outside the
	// 24 hour window, so it is the reliable way to reach a quiet rider.
	SendRiderTemplate(ctx context.Context, businessID uuid.UUID, phone, template string, params []string) (string, error)
	// RiderMessagingReady reports whether the store has a connected WhatsApp.
	RiderMessagingReady(ctx context.Context, businessID uuid.UUID) bool
}

// ErrRiderWindowClosed means Meta refused a free-form message because the rider
// has not written to the store in the last 24 hours. The caller must use an
// approved template instead of retrying the same message.
var ErrRiderWindowClosed = errors.New("the rider must message the store before you can send this")

// WhatsAppRiderMessenger sends rider messages over the store's connected
// WhatsApp number.
type WhatsAppRiderMessenger struct {
	service *whatsapp.Service
}

// NewWhatsAppRiderMessenger adapts the WhatsApp integration to the rider
// messenger interface.
func NewWhatsAppRiderMessenger(service *whatsapp.Service) *WhatsAppRiderMessenger {
	return &WhatsAppRiderMessenger{service: service}
}

// RiderMessagingReady reports a connected WhatsApp number for the store.
func (m *WhatsAppRiderMessenger) RiderMessagingReady(ctx context.Context, businessID uuid.UUID) bool {
	_, err := m.connection(ctx, businessID)
	return err == nil
}

// SendRiderMessage sends text or reply buttons to the rider and returns the
// provider message id.

func (m *WhatsAppRiderMessenger) SendRiderMessage(
	ctx context.Context,
	businessID uuid.UUID,
	phone, text string,
	buttons []RiderButton,
) (string, error) {

	logger := slog.Default().With(
		"business_id", businessID,
		"recipient", phone,
		"message_length", len(text),
		"button_count", len(buttons),
	)

	logger.Info("Sending WhatsApp rider message")

	connection, err := m.connection(ctx, businessID)
	if err != nil {
		logger.Error("Failed to retrieve WhatsApp connection",
			"error", err,
		)
		return "", err
	}

	logger.Info("WhatsApp connection retrieved",
		"connection_id", connection.ID,
	)

	request := whatsapp.SendMessageRequest{
		ConnectionID: connection.ID,
		Recipient:    phone,
		Text:         text,
	}

	if len(buttons) > 0 {
		if len(buttons) > 3 {
			logger.Warn("Button count exceeds WhatsApp limit; truncating",
				"original_count", len(buttons),
				"allowed_count", 3,
			)
			buttons = buttons[:3]
		}

		interactive := &meta.InteractiveMessage{
			Type: "button",
			Body: text,
		}

		for _, button := range buttons {
			logger.Debug("Adding interactive button",
				"button_id", button.ID,
				"button_title", button.Title,
			)

			interactive.Buttons = append(
				interactive.Buttons,
				meta.InteractiveButton{
					ID:    button.ID,
					Title: button.Title,
				},
			)
		}

		request.Interactive = interactive
		request.Text = ""

		logger.Info("Prepared interactive WhatsApp message",
			"button_count", len(interactive.Buttons),
		)
	} else {
		logger.Info("Prepared plain text WhatsApp message")
	}

	logger.Info("Calling WhatsApp messaging service")

	sent, err := m.service.SendMessage(ctx, request)
	if err != nil {
		if isWhatsAppWindowClosed(err) {
			logger.Warn("WhatsApp messaging window is closed",
				"error", err,
			)
			return "", ErrRiderWindowClosed
		}

		logger.Error("WhatsApp provider failed to send rider message",
			"error", err,
		)

		return "", fmt.Errorf("send rider message: %w", err)
	}

	logger.Info("WhatsApp rider message sent successfully",
		"provider_message_id", sent.ProviderMessageID,
	)

	return sent.ProviderMessageID, nil
}

// SendRiderTemplate sends an approved template and returns the provider message
// id. The buttons (On my way, Delayed 10 min, Cannot make it) live in the
// approved template itself, so only the body variables are sent here.
func (m *WhatsAppRiderMessenger) SendRiderTemplate(ctx context.Context, businessID uuid.UUID, phone, template string, params []string) (string, error) {
	connection, err := m.connection(ctx, businessID)
	if err != nil {
		return "", err
	}
	sent, err := m.service.SendMessage(ctx, whatsapp.SendMessageRequest{
		ConnectionID:   connection.ID,
		Recipient:      phone,
		TemplateName:   template,
		TemplateParams: params,
	})
	if err != nil {
		return "", fmt.Errorf("send rider template: %w", err)
	}
	return sent.ProviderMessageID, nil
}

// connection returns the store's connected WhatsApp number.
func (m *WhatsAppRiderMessenger) connection(ctx context.Context, businessID uuid.UUID) (*models.ChannelConnection, error) {
	if m == nil || m.service == nil {
		return nil, fmt.Errorf("whatsapp is not configured")
	}
	connections, err := m.service.Status(ctx, businessID)
	if err != nil {
		return nil, fmt.Errorf("load whatsapp connections: %w", err)
	}
	for i := range connections {
		if connections[i].Status == models.ChannelConnectionStatusConnected {
			return &connections[i], nil
		}
	}
	return nil, fmt.Errorf("this store has no connected WhatsApp number")
}

// isWhatsAppWindowClosed spots Meta's re-engagement error, which means the
// message needs an approved template.
func isWhatsAppWindowClosed(err error) bool {
	var apiErr *meta.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == 131047 || apiErr.Code == 131026
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "131047") || strings.Contains(text, "re-engagement")
}

// StubRiderMessenger records messages instead of sending them. Tests and local
// runs use it so no real WhatsApp traffic leaves the machine.
type StubRiderMessenger struct {
	// Messages keeps every send in order.
	Messages []StubRiderMessage
	// Templates keeps every template send in order.
	Templates []StubRiderTemplate
	// Fail, when set, is returned by every send.
	Fail error
	// Ready overrides the readiness answer for tests.
	Ready bool
}

// StubRiderMessage is one recorded send.
type StubRiderMessage struct {
	BusinessID uuid.UUID
	Phone      string
	Text       string
	Buttons    []RiderButton
}

// StubRiderTemplate is one recorded template send.
type StubRiderTemplate struct {
	BusinessID uuid.UUID
	Phone      string
	Template   string
	Params     []string
}

// SendRiderMessage records the message and returns a fake provider id.
func (s *StubRiderMessenger) SendRiderMessage(_ context.Context, businessID uuid.UUID, phone, text string, buttons []RiderButton) (string, error) {
	if s.Fail != nil {
		return "", s.Fail
	}
	s.Messages = append(s.Messages, StubRiderMessage{BusinessID: businessID, Phone: phone, Text: text, Buttons: buttons})
	return fmt.Sprintf("stub-%d", len(s.Messages)), nil
}

// SendRiderTemplate records the template send and returns a fake provider id.
func (s *StubRiderMessenger) SendRiderTemplate(_ context.Context, businessID uuid.UUID, phone, template string, params []string) (string, error) {
	if s.Fail != nil {
		return "", s.Fail
	}
	s.Templates = append(s.Templates, StubRiderTemplate{BusinessID: businessID, Phone: phone, Template: template, Params: params})
	return fmt.Sprintf("stub-template-%d", len(s.Templates)), nil
}

// RiderMessagingReady reports the stub readiness flag.
func (s *StubRiderMessenger) RiderMessagingReady(context.Context, uuid.UUID) bool {
	if s == nil {
		return false
	}
	return s.Ready
}
