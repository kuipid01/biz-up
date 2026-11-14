package workflows

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

func TestGenerateWorkflowEndpointReturnsGraph(t *testing.T) {
	app := fiber.New()
	handler := NewHandler(&Service{})
	app.Post("/generate",
		func(c fiber.Ctx) error {
			c.Locals("business_id", uuid.New())
			return c.Next()
		},
		handler.GenerateWorkflow,
	)

	request := httptest.NewRequest(
		"POST",
		"/generate",
		strings.NewReader(`{"prompt":"When payment is confirmed, send a WhatsApp receipt and notify me."}`),
	)
	request.Header.Set("Content-Type", "application/json")

	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer response.Body.Close()

	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != 200 {
		t.Fatalf("expected 200, got %d: %s", response.StatusCode, raw)
	}

	var result GenerateWorkflowResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.Name == "" || len(result.Graph.Nodes) == 0 || len(result.Graph.Edges) == 0 {
		t.Fatalf("incomplete generated graph: %+v", result)
	}
	if result.Graph.Nodes[0].Category != "trigger" {
		t.Errorf("expected the first node to be a trigger, got %q", result.Graph.Nodes[0].Category)
	}
}

func TestGenerateWorkflowEndpointRejectsEmptyPrompt(t *testing.T) {
	app := fiber.New()
	handler := NewHandler(&Service{})
	app.Post("/generate",
		func(c fiber.Ctx) error {
			c.Locals("business_id", uuid.New())
			return c.Next()
		},
		handler.GenerateWorkflow,
	)

	request := httptest.NewRequest("POST", "/generate", strings.NewReader(`{"prompt":" "}`))
	request.Header.Set("Content-Type", "application/json")

	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode == 200 {
		t.Fatal("expected a non-200 response for an empty prompt")
	}
}
