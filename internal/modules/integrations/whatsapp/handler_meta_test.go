package whatsapp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
)

func newMetaWebhookTestApp(t *testing.T, service *Service) *fiber.App {
	t.Helper()
	app := fiber.New()
	RegisterPublicRoutes(app.Group("/api/v1/integrations/whatsapp"), NewHandler(service))
	return app
}

func TestMetaWebhookVerifyHandshake(t *testing.T) {
	service := NewServiceWithClients(newMockRepository(), nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-me", "v21.0", "", "")
	app := newMetaWebhookTestApp(t, service)

	request := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/integrations/whatsapp/webhook/meta?hub.mode=subscribe&hub.verify_token=verify-me&hub.challenge=987654",
		nil,
	)
	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test returned error: %v", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.StatusCode)
	}
	body, _ := io.ReadAll(response.Body)
	if string(body) != "987654" {
		t.Errorf("expected the challenge echoed back, got %q", string(body))
	}

	badRequest := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/integrations/whatsapp/webhook/meta?hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=987654",
		nil,
	)
	badResponse, err := app.Test(badRequest)
	if err != nil {
		t.Fatalf("app.Test returned error: %v", err)
	}
	defer badResponse.Body.Close()
	if badResponse.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for a wrong verify token, got %d", badResponse.StatusCode)
	}
}

func TestMetaWebhookRejectsUnsignedRequests(t *testing.T) {
	service := NewServiceWithClients(newMockRepository(), nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-me", "v21.0", "", "")
	app := newMetaWebhookTestApp(t, service)

	payload := textWebhookPayload("123456", "2348012345678", "wamid.UNSIGNED", "Hello")
	request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/whatsapp/webhook/meta", bytes.NewReader(payload))
	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test returned error: %v", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", response.StatusCode)
	}
}

func TestMetaWebhookAcceptsSignedMessage(t *testing.T) {
	repo := newMockRepository()
	seedMetaConnection(t, repo, "123456")

	service := NewServiceWithClients(repo, nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-me", "v21.0", "", "")
	app := newMetaWebhookTestApp(t, service)

	payload := textWebhookPayload("123456", "2348012345678", "wamid.SIGNED", "Do you deliver?")
	request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/whatsapp/webhook/meta", bytes.NewReader(payload))
	request.Header.Set("X-Hub-Signature-256", signPayload(testAppSecret, payload))

	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test returned error: %v", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("expected 200, got %d: %s", response.StatusCode, string(body))
	}

	var result MetaWebhookResult
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.Messages != 1 {
		t.Errorf("expected one message, got %+v", result)
	}
	if len(repo.deliveries) != 1 || repo.deliveries[0].Text != "Do you deliver?" {
		t.Errorf("expected the inbound message to be recorded, got %+v", repo.deliveries)
	}
}
