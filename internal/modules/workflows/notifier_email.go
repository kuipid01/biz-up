package workflows

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/email"
)

// EmailNotifier adapts the platform mail sender to the engine's Notifier
// interface. It uses the same provider (demo or Brevo) as transactional mail,
// so no separate email configuration is required.
type EmailNotifier struct {
	Sender email.Sender
	// UsageHook reports a successful delivery to billing. It is best-effort:
	// the email has already left the building, so billing failure must not
	// trigger a resend.
	UsageHook func(ctx context.Context, businessID uuid.UUID, providerMessageID string, occurredAt time.Time) error
}

func (n EmailNotifier) Send(ctx context.Context, businessID uuid.UUID, channel, recipient, text string) (string, error) {
	if channel != "email" {
		return "", fmt.Errorf("the %s channel is not configured for email", channel)
	}
	if strings.TrimSpace(recipient) == "" {
		return "", fmt.Errorf("no recipient is available for this notification")
	}
	if n.Sender == nil {
		return "", fmt.Errorf("email delivery is not configured on this server")
	}
	body := strings.TrimSpace(text)
	subject := emailSubject(body)
	htmlBody := email.Document(email.DocumentInput{
		Title:      "Biztika",
		Preheader:  firstLine(body, 140),
		Sections:   []string{email.Paragraph(body, "left")},
		FooterNote: "You received this email from Biztika.",
	})
	message := email.Message{
		To:      strings.TrimSpace(recipient),
		Subject: subject,
		HTML:    htmlBody,
		Text:    body,
	}
	messageID := ""
	if sender, ok := n.Sender.(interface {
		SendWithID(context.Context, email.Message) (string, error)
	}); ok {
		id, err := sender.SendWithID(ctx, message)
		if err != nil {
			return "", fmt.Errorf("send email: %w", err)
		}
		messageID = id
	} else if err := n.Sender.Send(ctx, message); err != nil {
		return "", fmt.Errorf("send email: %w", err)
	}
	if messageID == "" {
		// Nothing was accepted by a provider (dry run or a sender without
		// ids), so there is nothing to bill and no id to report.
		return "", nil
	}
	if n.UsageHook != nil {
		_ = n.UsageHook(ctx, businessID, messageID, time.Now().UTC())
	}
	return messageID, nil
}

func emailSubject(text string) string {
	line := strings.TrimSpace(text)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if line == "" {
		return "Biztika notification"
	}
	if len(line) > 120 {
		line = line[:120]
	}
	return line
}

// firstLine returns the first line of text, capped for a preview line.
func firstLine(text string, limit int) string {
	line := strings.TrimSpace(text)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if len(line) > limit {
		line = line[:limit]
	}
	return line
}

// ChannelNotifier routes a notification to the adapter for its channel. An
// unknown channel is an explicit error rather than a silent no-op.
type ChannelNotifier map[string]Notifier

func (n ChannelNotifier) Send(ctx context.Context, businessID uuid.UUID, channel, recipient, text string) (string, error) {
	adapter, ok := n[strings.ToLower(strings.TrimSpace(channel))]
	if !ok || adapter == nil {
		return "", fmt.Errorf("the %s channel is not configured", channel)
	}
	return adapter.Send(ctx, businessID, strings.ToLower(strings.TrimSpace(channel)), recipient, text)
}
