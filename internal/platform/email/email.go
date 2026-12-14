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
	// HTML is the rendered body. When present the transport sends it as the
	// HTML part and Text remains the plain-text fallback.
	HTML    string
	ReplyTo string
	// From overrides the configured sender name only, so a merchant can present
	// their store name without owning the domain.
	From string
	// FromAddress is a merchant sender the provider has verified. When empty
	// the transport's configured platform address is used.
	FromAddress string
	// ListUnsubscribe, when set to a safe absolute https address, is sent as
	// the List-Unsubscribe mail header. The system mail layer adds it for
	// marketing mail only; transactional mail never carries it.
	ListUnsubscribe string
}

// IDTransport is implemented by providers that return the id they assigned to
// an accepted message. Billing and delivery tracking key on that id.
type IDTransport interface {
	SendWithID(context.Context, Message) (string, error)
}

// Transport is one mail provider adapter. Brevo is the current delivery
// platform; adding Mailtrap (or any other provider) means implementing this
// interface and selecting it in newMailSender, without touching the modules.
type Transport interface {
	Send(context.Context, Message) error
}

// Sender is what the application depends on: a provider-agnostic mail entry
// point. Callers never decide delivery; the mailer's live switch
// (MAIL_SEND_LIVE) decides whether a message is delivered or only printed to
// the console.
type Sender interface {
	Send(ctx context.Context, message Message) error
}

// Mailer is the single send path for transactional mail. live mirrors
// MAIL_SEND_LIVE: false turns every send into a console dry run without
// touching any module.
type Mailer struct {
	transport Transport
	logger    *slog.Logger
	live      bool
}

func NewMailer(transport Transport, logger *slog.Logger, live bool) *Mailer {
	if logger == nil {
		logger = slog.Default()
	}
	return &Mailer{transport: transport, logger: logger, live: live}
}

// Send delivers message through the configured transport when the mailer is
// live. When it is not (MAIL_SEND_LIVE=false) nothing leaves the process: the
// full message is printed to the console and nil is returned, so a caller can
// preview mail without a demo provider.
func (mailer *Mailer) Send(ctx context.Context, message Message) error {
	_, err := mailer.SendWithID(ctx, message)
	return err
}

// SendWithID delivers the message and returns the provider's message id. When
// the mailer is not live nothing leaves the process, the full message is
// logged, and an empty id is returned so callers never bill a dry run.
func (mailer *Mailer) SendWithID(ctx context.Context, message Message) (string, error) {
	if err := ValidateMessage(message); err != nil {
		return "", err
	}
	if !mailer.live {
		mailer.logger.Info("email (MAIL_SEND_LIVE=false, not sent)",
			"to", message.To,
			"subject", message.Subject,
			"html", message.HTML,
			"text", message.Text,
		)
		return "", nil
	}
	if mailer.transport == nil {
		return "", fmt.Errorf("no email transport is configured")
	}
	if transport, ok := mailer.transport.(IDTransport); ok {
		return transport.SendWithID(ctx, message)
	}
	if err := mailer.transport.Send(ctx, message); err != nil {
		return "", err
	}
	return "", nil
}

// DemoMessage is one captured message from the development mail sender. It is
// never delivered; it exists so a live test can read what the app would send.
type DemoMessage struct {
	To      string    `json:"to"`
	Subject string    `json:"subject"`
	Text    string    `json:"text"`
	HTML    string    `json:"html"`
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
	_, err := sender.SendWithID(ctx, message)
	return err
}

func (sender *DemoSender) SendWithID(ctx context.Context, message Message) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := ValidateMessage(message); err != nil {
		return "", err
	}
	sender.logger.Info("demo email (not sent)",
		"to", message.To,
		"subject", message.Subject,
		"text", message.Text,
	)
	sender.mu.Lock()
	sender.outbox = append(sender.outbox, DemoMessage{
		To: message.To, Subject: message.Subject, Text: message.Text, HTML: message.HTML, SentAt: time.Now().UTC(),
	})
	if len(sender.outbox) > demoOutboxLimit {
		sender.outbox = append([]DemoMessage(nil), sender.outbox[len(sender.outbox)-demoOutboxLimit:]...)
	}
	sender.mu.Unlock()
	return "", nil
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
	TextContent string `json:"textContent,omitempty"`
	HtmlContent string `json:"htmlContent,omitempty"`
	ReplyTo     *struct {
		Email string `json:"email"`
	} `json:"replyTo,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func (sender *BrevoSender) Send(ctx context.Context, message Message) error {
	_, err := sender.SendWithID(ctx, message)
	return err
}

func (sender *BrevoSender) SendWithID(ctx context.Context, message Message) (string, error) {
	if err := ValidateMessage(message); err != nil {
		return "", err
	}
	payload := brevoRequest{
		Subject:     message.Subject,
		TextContent: message.Text,
		HtmlContent: message.HTML,
	}
	if message.HTML != "" {
		payload.Headers = map[string]string{"X-Mailin-custom": "biztika-email-studio"}
	}
	if IsSafeURL(message.ListUnsubscribe) {
		if payload.Headers == nil {
			payload.Headers = map[string]string{}
		}
		payload.Headers["List-Unsubscribe"] = "<" + strings.TrimSpace(message.ListUnsubscribe) + ">"
		payload.Headers["List-Unsubscribe-Post"] = "List-Unsubscribe=One-Click"
	}
	if replyTo := strings.TrimSpace(message.ReplyTo); replyTo != "" {
		payload.ReplyTo = &struct {
			Email string `json:"email"`
		}{Email: replyTo}
	}
	payload.Sender.Name = sender.fromName
	if name := strings.TrimSpace(message.From); name != "" {
		payload.Sender.Name = name
	}
	payload.Sender.Email = sender.from
	if address := strings.TrimSpace(message.FromAddress); address != "" {
		payload.Sender.Email = address
	}
	payload.To = append(payload.To, struct {
		Email string `json:"email"`
	}{Email: message.To})

	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode Brevo email: %w", err)
	}
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, sender.apiURL, bytes.NewReader(body),
	)
	if err != nil {
		return "", fmt.Errorf("create Brevo email request: %w", err)
	}
	request.Header.Set("api-key", sender.apiKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	response, err := sender.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("send Brevo email: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		if explanation := brevoErrorDetail(detail); explanation != "" {
			return "", fmt.Errorf("send Brevo email: provider returned HTTP %d: %s", response.StatusCode, explanation)
		}
		return "", fmt.Errorf("send Brevo email: provider returned HTTP %d", response.StatusCode)
	}
	var accepted struct {
		MessageID string `json:"messageId"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&accepted); err != nil {
		return "", nil
	}
	return accepted.MessageID, nil
}

// brevoErrorDetail extracts the human-readable reason from a Brevo error body
// so a failed send says why (invalid recipient, unverified sender, ...) instead
// of only its status code.
func brevoErrorDetail(body []byte) string {
	var payload struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	detail := strings.TrimSpace(payload.Message)
	if detail == "" {
		detail = strings.TrimSpace(payload.Code)
	}
	if len(detail) > 200 {
		detail = detail[:200]
	}
	return detail
}

func ValidateMessage(message Message) error {
	if strings.TrimSpace(message.To) == "" ||
		strings.TrimSpace(message.Subject) == "" ||
		(strings.TrimSpace(message.Text) == "" && strings.TrimSpace(message.HTML) == "") {
		return fmt.Errorf("email recipient, subject, and body are required")
	}
	return nil
}
