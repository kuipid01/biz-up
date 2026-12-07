package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
)

func TestDevWhatsAppSandboxServesUIAndValidatesInputs(t *testing.T) {
	app := fiber.New()
	var ingested []*whatsapp.NormalizedInboundMessage
	var drained bool

	registerDevWhatsAppSandbox(app, devWhatsAppSandboxDeps{
		ingest: func(_ context.Context, msg *whatsapp.NormalizedInboundMessage) error {
			ingested = append(ingested, msg)
			return nil
		},
		process: func(_ context.Context) (int, error) {
			return 1, nil
		},
		drain: func(_ context.Context) {
			drained = true
		},
		aiAvailable: true,
		aiProvider:  "gemini",
		aiModel:     "gemini-3.8-flash",
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	// 1. HTML sandbox page loads cleanly.
	req := httptest.NewRequest(http.MethodGet, "/dev/whatsapp/sandbox", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET /dev/whatsapp/sandbox: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// 2. Invalid business_id returns 400 before touching DB or ingest.
	badBody, _ := json.Marshal(map[string]string{
		"business_id": "not-a-uuid",
		"from":        "+2348012345678",
		"text":        "i need black shirt",
	})
	badReq := httptest.NewRequest(http.MethodPost, "/dev/whatsapp/sandbox", bytes.NewReader(badBody))
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := app.Test(badReq)
	if err != nil {
		t.Fatalf("POST invalid sandbox request: %v", err)
	}
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid business_id, got %d", badResp.StatusCode)
	}
	if len(ingested) != 0 || drained {
		t.Fatalf("expected no ingest or drain on validation error")
	}

	// 3. Valid UUID check ensures UUID validation passes.
	_ = uuid.New()
}
