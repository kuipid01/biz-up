package email

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type recordingTransport struct {
	message Message
	sent    bool
}

func (transport *recordingTransport) Send(_ context.Context, message Message) error {
	transport.message = message
	transport.sent = true
	return nil
}

func TestMailerPrintsInsteadOfSendingWhenDryRun(t *testing.T) {
	var logs bytes.Buffer
	transport := &recordingTransport{}
	mailer := NewMailer(transport, slog.New(slog.NewTextHandler(&logs, nil)), false)

	message := Message{To: "user@example.com", Subject: "Verify your email", Text: "Your code is 123456"}
	if err := mailer.Send(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if transport.sent {
		t.Fatal("a dry-run mailer handed the message to the transport")
	}
	printed := logs.String()
	for _, want := range []string{"MAIL_SEND_LIVE=false", "user@example.com", "Verify your email", "Your code is 123456"} {
		if !strings.Contains(printed, want) {
			t.Fatalf("console output %q is missing %q", printed, want)
		}
	}
}

func TestMailerSendsThroughTransportWhenLive(t *testing.T) {
	transport := &recordingTransport{}
	mailer := NewMailer(transport, slog.New(slog.NewTextHandler(io.Discard, nil)), true)

	message := Message{To: "user@example.com", Subject: "Verify", Text: "Code 123456"}
	if err := mailer.Send(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if !transport.sent || transport.message.To != message.To || transport.message.Text != message.Text {
		t.Fatalf("live send did not reach the transport: sent=%v message=%+v", transport.sent, transport.message)
	}
}

func TestDemoSenderLogsVerificationCode(t *testing.T) {
	var logs bytes.Buffer
	sender := NewDemoSender(slog.New(slog.NewTextHandler(&logs, nil)))

	if err := sender.Send(context.Background(), Message{
		To:      "user@example.com",
		Subject: "Verify your email",
		Text:    "Your verification code is 123456",
	}); err != nil {
		t.Fatal(err)
	}

	if got := logs.String(); !strings.Contains(got, "demo email (not sent)") ||
		!strings.Contains(got, "123456") {
		t.Fatalf("demo sender log = %q, want the verification code", got)
	}
}

func TestBrevoSenderSendsTransactionalEmail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", request.Method)
		}
		if request.URL.Path != "/v3/smtp/email" {
			t.Errorf("path = %q", request.URL.Path)
		}
		if got := request.Header.Get("api-key"); got != "test-api-key" {
			t.Errorf("api-key = %q", got)
		}

		var payload struct {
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
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if payload.Sender.Name != "Biztika" || payload.Sender.Email != "auth@example.com" {
			t.Errorf("sender = (%q, %q)", payload.Sender.Name, payload.Sender.Email)
		}
		if len(payload.To) != 1 || payload.To[0].Email != "user@example.com" {
			t.Errorf("recipients = %+v", payload.To)
		}
		if payload.Subject != "Verify" || payload.TextContent != "Code 123456" {
			t.Errorf("email content = (%q, %q)", payload.Subject, payload.TextContent)
		}
		writer.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	sender := NewBrevoSender("test-api-key", "auth@example.com", "Biztika")
	sender.apiURL = server.URL + "/v3/smtp/email"
	if err := sender.Send(context.Background(), Message{
		To:      "user@example.com",
		Subject: "Verify",
		Text:    "Code 123456",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBrevoSenderReportsProviderFailureWithoutResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte("provider-secret-detail"))
	}))
	defer server.Close()

	sender := NewBrevoSender("test-api-key", "auth@example.com", "Biztika")
	sender.apiURL = server.URL
	err := sender.Send(context.Background(), Message{
		To:      "user@example.com",
		Subject: "Verify",
		Text:    "Code 123456",
	})
	if err == nil {
		t.Fatal("Send() succeeded for an unauthorized provider response")
	}
	if got := err.Error(); got == "" || got == "provider-secret-detail" {
		t.Fatalf("Send() error = %q, want a sanitized provider status", got)
	}
}

func TestDemoSenderCapturesMailForInspection(t *testing.T) {
	sender := NewDemoSender(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)))
	for _, subject := range []string{"First", "Second"} {
		if err := sender.Send(context.Background(), Message{
			To: "merchant@example.com", Subject: subject, Text: "Order received",
		}); err != nil {
			t.Fatal(err)
		}
	}

	messages := sender.Messages()
	if len(messages) != 2 {
		t.Fatalf("captured %d messages, want 2", len(messages))
	}
	if messages[0].Subject != "Second" || messages[1].Subject != "First" {
		t.Fatalf("messages are not newest first: %+v", messages)
	}
	if messages[0].To != "merchant@example.com" || messages[0].SentAt.IsZero() {
		t.Fatalf("captured message lost its recipient or timestamp: %+v", messages[0])
	}

	sender.Clear()
	if got := sender.Messages(); len(got) != 0 {
		t.Fatalf("Clear left %d messages", len(got))
	}
}
