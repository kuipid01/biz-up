package email

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Message struct {
	To      string
	Subject string
	Text    string
}

type Sender interface {
	Send(context.Context, Message) error
}

// DemoMessage is one captured message from the development mail sender. It is
// never delivered; it exists so a live test can read what the app would send.
type DemoMessage struct {
	To      string    `json:"to"`
	Subject string    `json:"subject"`
	Text    string    `json:"text"`
	SentAt  time.Time `json:"sent_at"`
}

// demoOutboxLimit bounds memory in a long-running development process.
const demoOutboxLimit = 100

type DemoSender struct {
	logger *slog.Logger
	mu     sync.Mutex
	outbox []DemoMessage
}

func NewDemoSender(logger *slog.Logger) *DemoSender {
	if logger == nil {
		logger = slog.Default()
	}
	return &DemoSender{logger: logger}
}

func (sender *DemoSender) Send(ctx context.Context, message Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ValidateMessage(message); err != nil {
		return err
	}
	sender.logger.Info("demo email (not sent)",
		"to", message.To,
		"subject", message.Subject,
		"text", message.Text,
	)
	sender.mu.Lock()
	sender.outbox = append(sender.outbox, DemoMessage{
		To: message.To, Subject: message.Subject, Text: message.Text, SentAt: time.Now().UTC(),
	})
	if len(sender.outbox) > demoOutboxLimit {
		sender.outbox = append([]DemoMessage(nil), sender.outbox[len(sender.outbox)-demoOutboxLimit:]...)
	}
	sender.mu.Unlock()
	return nil
}

// Messages returns the captured mail, newest first.
func (sender *DemoSender) Messages() []DemoMessage {
	sender.mu.Lock()
	defer sender.mu.Unlock()
	out := make([]DemoMessage, 0, len(sender.outbox))
	for i := len(sender.outbox) - 1; i >= 0; i-- {
		out = append(out, sender.outbox[i])
	}
	return out
}

// Clear empties the captured mail so a new test run starts clean.
func (sender *DemoSender) Clear() {
	sender.mu.Lock()
	sender.outbox = nil
	sender.mu.Unlock()
}

type BrevoSender struct {
	apiKey   string
	from     string
	fromName string
	client   *http.Client
	apiURL   string
}

func NewBrevoSender(apiKey, from, fromName string) *BrevoSender {
	return &BrevoSender{
		apiKey:   apiKey,
		from:     from,
		fromName: fromName,
		client:   &http.Client{Timeout: 10 * time.Second},
		apiURL:   "https://api.brevo.com/v3/smtp/email",
	}
}

type brevoRequest struct {
	Sender struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	} `json:"sender"`
	To []struct {
		Email string `json:"email"`
	} `json:"to"`
	Subject     string `json:"subject"`
	TextContent string `json:"textContent"`
}

func (sender *BrevoSender) Send(ctx context.Context, message Message) error {
	if err := ValidateMessage(message); err != nil {
		return err
	}
	payload := brevoRequest{
		Subject:     message.Subject,
		TextContent: message.Text,
	}
	payload.Sender.Name = sender.fromName
	payload.Sender.Email = sender.from
	payload.To = append(payload.To, struct {
		Email string `json:"email"`
	}{Email: message.To})

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode Brevo email: %w", err)
	}
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, sender.apiURL, bytes.NewReader(body),
	)
	if err != nil {
		return fmt.Errorf("create Brevo email request: %w", err)
	}
	request.Header.Set("api-key", sender.apiKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	response, err := sender.client.Do(request)
	if err != nil {
		return fmt.Errorf("send Brevo email: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return fmt.Errorf("send Brevo email: provider returned HTTP %d", response.StatusCode)
	}
	return nil
}

func ValidateMessage(message Message) error {
	if strings.TrimSpace(message.To) == "" ||
		strings.TrimSpace(message.Subject) == "" ||
		strings.TrimSpace(message.Text) == "" {
		return fmt.Errorf("email recipient, subject, and body are required")
	}
	return nil
}
