package whatsapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
)

func newMetaDeletionTestApp(t *testing.T, service *Service) *fiber.App {
	t.Helper()
	app := fiber.New()
	handler := NewHandler(service)
	RegisterPublicRoutes(app.Group("/api/v1/integrations/whatsapp"), handler)
	RegisterMetaDeletionRoutes(app.Group("/api/v1/integrations/meta"), handler)
	return app
}

func formPost(t *testing.T, app *fiber.App, path, signed string) (*http.Response, []byte) {
	t.Helper()
	body := url.Values{"signed_request": {signed}}.Encode()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("app.Test returned error: %v", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response, raw
}

func TestMetaDataDeletionHTTPCallbackAndStatus(t *testing.T) {
	svc, repo := newMetaDeletionTestService(t)
	addMetaConnection(t, svc, repo, "fb-http-1")
	app := newMetaDeletionTestApp(t, svc)
	signed := buildMetaSignedRequest(testAppSecret, "fb-http-1", time.Now().Add(time.Hour))

	response, raw := formPost(t, app, "/api/v1/integrations/meta/data-deletion", signed)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, body = %s", response.StatusCode, raw)
	}
	var result struct {
		URL              string `json:"url"`
		ConfirmationCode string `json:"confirmation_code"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode callback response: %v", err)
	}
	if result.ConfirmationCode == "" {
		t.Fatal("callback response has no confirmation_code")
	}
	if result.URL != "https://biztika.example/data-deletion/status/"+result.ConfirmationCode {
		t.Fatalf("callback url = %q", result.URL)
	}
	if strings.Contains(string(raw), "fb-http-1") {
		t.Fatal("callback response leaked the raw Meta user ID")
	}

	// The request is durable and pending until the background worker runs.
	statusRequest := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/integrations/meta/data-deletion/status?code="+url.QueryEscape(result.ConfirmationCode),
		nil,
	)
	statusResponse, err := app.Test(statusRequest)
	if err != nil {
		t.Fatalf("status app.Test: %v", err)
	}
	defer statusResponse.Body.Close()
	statusRaw, _ := io.ReadAll(statusResponse.Body)
	if statusResponse.StatusCode != http.StatusOK {
		t.Fatalf("status endpoint = %d, body = %s", statusResponse.StatusCode, statusRaw)
	}
	if !strings.Contains(string(statusRaw), `"status":"received"`) {
		t.Fatalf("status body = %s", statusRaw)
	}
	if strings.Contains(string(statusRaw), "fb-http-1") || strings.Contains(string(statusRaw), "provider_user") {
		t.Fatal("status response exposed personal or internal data")
	}

	// The old /whatsapp path stays as an alias and deduplicates the request.
	aliasResponse, aliasRaw := formPost(t, app, "/api/v1/integrations/whatsapp/data-deletion", signed)
	if aliasResponse.StatusCode != http.StatusOK {
		t.Fatalf("alias status = %d, body = %s", aliasResponse.StatusCode, aliasRaw)
	}
	var aliasResult struct {
		ConfirmationCode string `json:"confirmation_code"`
	}
	_ = json.Unmarshal(aliasRaw, &aliasResult)
	if aliasResult.ConfirmationCode != result.ConfirmationCode {
		t.Fatalf("alias code = %q, want %q", aliasResult.ConfirmationCode, result.ConfirmationCode)
	}
}

func TestMetaDataDeletionHTTPValidationAndUnknownCode(t *testing.T) {
	svc, _ := newMetaDeletionTestService(t)
	app := newMetaDeletionTestApp(t, svc)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/meta/data-deletion", nil)
	response, err := app.Test(request)
	if err != nil {
		t.Fatalf("missing signed request app.Test: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing signed_request status = %d, want 400", response.StatusCode)
	}

	badResponse, _ := formPost(t, app, "/api/v1/integrations/meta/data-deletion", "bad.signature")
	if badResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad signed_request status = %d, want 400", badResponse.StatusCode)
	}

	statusRequest := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/integrations/meta/data-deletion/status?code=UNKNOWNCODE",
		nil,
	)
	statusResponse, err := app.Test(statusRequest)
	if err != nil {
		t.Fatalf("unknown code app.Test: %v", err)
	}
	statusResponse.Body.Close()
	if statusResponse.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown code status = %d, want 404", statusResponse.StatusCode)
	}

	unconfigured := newTestService(newMockRepository(), nil, (*meta.Client)(nil))
	unconfiguredApp := newMetaDeletionTestApp(t, unconfigured)
	signed := buildMetaSignedRequest("secret", "fb-http-2", time.Now().Add(time.Hour))
	noSecretResponse, _ := formPost(t, unconfiguredApp, "/api/v1/integrations/meta/data-deletion", signed)
	if noSecretResponse.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("missing app secret status = %d, want 503", noSecretResponse.StatusCode)
	}
}
