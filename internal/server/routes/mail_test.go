package routes

import (
	"log/slog"
	"testing"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/platform/email"
)

func TestNewMailSenderHonoursBrevoInDevelopment(t *testing.T) {
	sender, err := newMailSender(&config.Config{
		Environment:  "development",
		MailProvider: "brevo",
		BrevoAPIKey:  "test-api-key",
		MailFrom:     "orders@example.com",
	}, slog.Default())
	if err != nil {
		t.Fatalf("newMailSender: %v", err)
	}
	if _, ok := sender.(*email.BrevoSender); !ok {
		t.Fatalf("sender = %T, want *email.BrevoSender", sender)
	}
}

func TestNewMailSenderDefaultsToDemo(t *testing.T) {
	sender, err := newMailSender(&config.Config{
		Environment:  "development",
		MailProvider: "demo",
	}, slog.Default())
	if err != nil {
		t.Fatalf("newMailSender: %v", err)
	}
	if _, ok := sender.(*email.DemoSender); !ok {
		t.Fatalf("sender = %T, want *email.DemoSender", sender)
	}
}
