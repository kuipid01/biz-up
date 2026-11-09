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

type DemoSender struct {
	logger *slog.Logger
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
	return nil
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
