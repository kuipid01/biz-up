package whatsapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
	"github.com/kuipid01/bizup/internal/platform/crypto"
)

const testAppSecret = "meta-app-secret"

func newMetaClientForTest(t *testing.T, handler http.HandlerFunc) *meta.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return meta.NewClientWithBaseURL(server.URL, "v21.0", server.Client())
}

func signPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func textWebhookPayload(phoneNumberID, from, messageID, text string) []byte {
	return []byte(fmt.Sprintf(`{
	  "object": "whatsapp_business_account",
	  "entry": [{
	    "id": "waba-1",
	    "changes": [{
	      "field": "messages",
	      "value": {
	        "messaging_product": "whatsapp",
	        "metadata": {"display_phone_number": "15550100000", "phone_number_id": %q},
	        "contacts": [{"profile": {"name": "Ada"}, "wa_id": %q}],
	        "messages": [{
	          "from": %q,
	          "id": %q,
	          "timestamp": "1700000000",
	          "type": "text",
	          "text": {"body": %q}
	        }]
	      }
	    }]
	  }]
	}`, phoneNumberID, from, from, messageID, text))
}

func statusWebhookPayload(phoneNumberID, messageID, status string) []byte {
	return []byte(fmt.Sprintf(`{
	  "object": "whatsapp_business_account",
	  "entry": [{
	    "id": "waba-1",
	    "changes": [{
	      "field": "messages",
	      "value": {
	        "messaging_product": "whatsapp",
	        "metadata": {"display_phone_number": "15550100000", "phone_number_id": %q},
	        "statuses": [{
	          "id": %q,
	          "status": %q,
	          "timestamp": "1700000001",
	          "recipient_id": "2348012345678"
	        }]
	      }
	    }]
	  }]
	}`, phoneNumberID, messageID, status))
}

func seedMetaConnection(t *testing.T, repo *mockRepository, phoneNumberID string) *models.ChannelConnection {
	t.Helper()
	connection := &models.ChannelConnection{
		ID:            uuid.New(),
		BusinessID:    uuid.New(),
		ChannelType:   models.ChannelTypeWhatsApp,
		Provider:      ProviderMetaCloud,
		PhoneNumber:   "+15550100000",
		PhoneNumberID: phoneNumberID,
		DisplayName:   "WhatsApp",
		Status:        models.ChannelConnectionStatusConnected,
	}
	if err := repo.CreateConnection(context.Background(), connection); err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	if err := repo.CreateCredential(context.Background(), &models.ChannelCredential{
		ConnectionID:   connection.ID,
		CredentialType: models.ChannelCredentialTypeAccessToken,
		ValueEncrypted: "EAAG-test-token",
	}); err != nil {
		t.Fatalf("seed credential: %v", err)
	}
	return connection
}

func TestConnectMetaStoresConnectionAndToken(t *testing.T) {
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v21.0/123456" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"id":"123456","display_phone_number":"+1 555 010 0000","verified_name":"Biztika Test","quality_rating":"GREEN"}`))
	})

	repo := newMockRepository()
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.test")

	businessID := uuid.New()
	response, err := service.ConnectMeta(context.Background(), ConnectMetaRequest{
		BusinessID:    businessID,
		PhoneNumberID: "123456",
		AccessToken:   "EAAG-test-token",
	})
	if err != nil {
		t.Fatalf("ConnectMeta returned error: %v", err)
	}

	if response.PhoneNumber != "+15550100000" {
		t.Errorf("unexpected phone number %q", response.PhoneNumber)
	}
	if response.DisplayName != "Biztika Test" {
		t.Errorf("unexpected display name %q", response.DisplayName)
	}
	if response.WebhookURL != "https://api.biztika.test/api/v1/integrations/whatsapp/webhook/meta" {
		t.Errorf("unexpected webhook url %q", response.WebhookURL)
	}

	stored, err := repo.ByID(context.Background(), response.ConnectionID)
	if err != nil || stored == nil {
		t.Fatalf("expected a stored connection: %v", err)
	}
	if stored.Provider != ProviderMetaCloud || stored.PhoneNumberID != "123456" {
		t.Errorf("unexpected stored connection: %+v", stored)
	}

	credential, err := repo.GetCredential(context.Background(), response.ConnectionID, models.ChannelCredentialTypeAccessToken)
	if err != nil || credential == nil {
		t.Fatalf("expected a stored access token: %v", err)
	}
	if !crypto.IsEncrypted(credential.ValueEncrypted) {
		t.Errorf("expected the meta access token to be encrypted at rest")
	}
	if stored, err := service.decryptCredential(credential.ValueEncrypted); err != nil || stored != "EAAG-test-token" {
		t.Errorf("unexpected stored token %q (%v)", stored, err)
	}
}

func TestProcessMetaWebhookStoresInboundMessage(t *testing.T) {
	repo := newMockRepository()
	connection := seedMetaConnection(t, repo, "123456")

	service := newTestService(repo, nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	var received *NormalizedInboundMessage
	service.SetInboundHook(func(ctx context.Context, message *NormalizedInboundMessage) error {
		received = message
		return nil
	})

	payload := textWebhookPayload("123456", "2348012345678", "wamid.IN1", "I want to order rice")
	if !service.ValidateMetaSignature(payload, signPayload(testAppSecret, payload)) {
		t.Fatal("expected the signature to validate")
	}

	result, err := service.ProcessMetaWebhook(context.Background(), payload)
	if err != nil {
		t.Fatalf("ProcessMetaWebhook returned error: %v", err)
	}
	if result.Messages != 1 || result.Skipped != 0 {
		t.Errorf("unexpected result: %+v", result)
	}
	if len(repo.deliveries) != 1 {
		t.Fatalf("expected one delivery, got %d", len(repo.deliveries))
	}

	delivery := repo.deliveries[0]
	if delivery.Direction != models.ChannelMessageDirectionInbound {
		t.Errorf("expected inbound delivery, got %s", delivery.Direction)
	}
	if delivery.Text != "I want to order rice" {
		t.Errorf("unexpected delivery text %q", delivery.Text)
	}
	if delivery.BusinessID != connection.BusinessID {
		t.Errorf("delivery routed to the wrong business")
	}
	if received == nil || received.From != "+2348012345678" || received.Text != "I want to order rice" {
		t.Errorf("unexpected inbound hook message: %+v", received)
	}

	// Meta retries webhooks; the second pass must not duplicate the message.
	if _, err := service.ProcessMetaWebhook(context.Background(), payload); err != nil {
		t.Fatalf("second ProcessMetaWebhook returned error: %v", err)
	}
	if len(repo.deliveries) != 1 {
		t.Errorf("expected deduplication, got %d deliveries", len(repo.deliveries))
	}
}

func TestProcessMetaWebhookUpdatesDeliveryStatus(t *testing.T) {
	repo := newMockRepository()
	connection := seedMetaConnection(t, repo, "123456")
	repo.deliveries = append(repo.deliveries, &models.ChannelMessageDelivery{
		ConnectionID:      connection.ID,
		BusinessID:        connection.BusinessID,
		Direction:         models.ChannelMessageDirectionOutbound,
		Recipient:         "+2348012345678",
		ProviderMessageID: "wamid.OUT1",
		Status:            models.ChannelMessageDeliveryStatusSent,
	})

	service := newTestService(repo, nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	if _, err := service.ProcessMetaWebhook(context.Background(), statusWebhookPayload("123456", "wamid.OUT1", "delivered")); err != nil {
		t.Fatalf("ProcessMetaWebhook returned error: %v", err)
	}

	if repo.deliveries[0].Status != models.ChannelMessageDeliveryStatusDelivered {
		t.Errorf("expected delivered status, got %s", repo.deliveries[0].Status)
	}
}

func TestProcessMetaWebhookAutoProvisionsDefaultBusiness(t *testing.T) {
	repo := newMockRepository()
	businessID := uuid.New()

	service := newTestService(repo, nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", businessID.String(), "")

	payload := textWebhookPayload("999111", "2348012345678", "wamid.IN2", "Hello")
	result, err := service.ProcessMetaWebhook(context.Background(), payload)
	if err != nil {
		t.Fatalf("ProcessMetaWebhook returned error: %v", err)
	}
	if result.Messages != 1 {
		t.Errorf("expected one message, got %+v", result)
	}

	connections, _ := repo.ListForBusiness(context.Background(), businessID)
	if len(connections) != 1 {
		t.Fatalf("expected one auto-provisioned connection, got %d", len(connections))
	}
	if connections[0].PhoneNumberID != "999111" || connections[0].PhoneNumber != "+15550100000" {
		t.Errorf("unexpected connection: %+v", connections[0])
	}
	if len(repo.deliveries) != 1 || repo.deliveries[0].BusinessID != businessID {
		t.Errorf("expected the delivery to belong to the default business")
	}
}

func TestProcessMetaWebhookSkipsUnknownNumberWithoutDefault(t *testing.T) {
	repo := newMockRepository()
	service := newTestService(repo, nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	result, err := service.ProcessMetaWebhook(context.Background(), textWebhookPayload("000000", "2348012345678", "wamid.IN3", "Hello"))
	if err != nil {
		t.Fatalf("ProcessMetaWebhook returned error: %v", err)
	}
	if result.Skipped != 1 {
		t.Errorf("expected one skipped message, got %+v", result)
	}
	if len(repo.deliveries) != 0 {
		t.Errorf("expected no deliveries, got %d", len(repo.deliveries))
	}
}

func TestSendMessageUsesCloudAPIForMetaConnections(t *testing.T) {
	var path string
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		if len(raw) == 0 {
			t.Error("expected a request body")
		}
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.SENT1"}]}`))
	})

	repo := newMockRepository()
	connection := seedMetaConnection(t, repo, "123456")

	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	delivery, err := service.SendMessage(context.Background(), SendMessageRequest{
		ConnectionID: connection.ID,
		Recipient:    "+234 801 234 5678",
		Text:         "Your order is ready",
	})
	if err != nil {
		t.Fatalf("SendMessage returned error: %v", err)
	}

	if path != "/v21.0/123456/messages" {
		t.Errorf("unexpected send path %s", path)
	}
	if delivery.ProviderMessageID != "wamid.SENT1" {
		t.Errorf("unexpected provider message id %q", delivery.ProviderMessageID)
	}
	if delivery.Recipient != "+2348012345678" {
		t.Errorf("unexpected recipient %q", delivery.Recipient)
	}
	if delivery.Status != models.ChannelMessageDeliveryStatusSent {
		t.Errorf("unexpected delivery status %s", delivery.Status)
	}
}

func TestValidateMetaSignatureRejectsWrongSecret(t *testing.T) {
	repo := newMockRepository()
	service := newTestService(repo, nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	payload := textWebhookPayload("123456", "2348012345678", "wamid.IN4", "Hello")
	if service.ValidateMetaSignature(payload, signPayload("other-secret", payload)) {
		t.Fatal("expected a signature from another secret to be rejected")
	}
}

func TestConnectMetaEmbeddedRegistersStandardNumber(t *testing.T) {
	var subscribedWABA, registeredPIN, registeredNumber string
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v21.0/oauth/access_token":
			if r.URL.Query().Get("code") != "one-time-code" {
				t.Errorf("unexpected code %q", r.URL.Query().Get("code"))
			}
			_, _ = w.Write([]byte(`{"access_token":"EAAG-business-token","token_type":"bearer"}`))
		case r.URL.Path == "/v21.0/waba-1/subscribed_apps":
			subscribedWABA = "waba-1"
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.URL.Path == "/v21.0/999/register":
			registeredNumber = "999"
			raw, _ := io.ReadAll(r.Body)
			var payload map[string]any
			_ = json.Unmarshal(raw, &payload)
			registeredPIN, _ = payload["pin"].(string)
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.URL.Path == "/v21.0/999":
			_, _ = w.Write([]byte(`{"id":"999","display_phone_number":"+234 801 234 5678","verified_name":"Ada Stores","quality_rating":"GREEN"}`))
		case strings.HasSuffix(r.URL.Path, "/message_templates"):
			// Template auto-create runs in the background after signup.
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"data":[]}`))
			} else {
				_, _ = w.Write([]byte(`{"id":"tpl-embed","status":"PENDING"}`))
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})

	repo := newMockRepository()
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.test")
	service.SetMetaApp("app-id", "config-id")

	businessID := uuid.New()
	response, err := service.ConnectMetaEmbedded(context.Background(), ConnectMetaEmbeddedRequest{
		BusinessID:    businessID,
		Code:          "one-time-code",
		WABAID:        "waba-1",
		PhoneNumberID: "999",
		Mode:          "standard",
	})
	if err != nil {
		t.Fatalf("ConnectMetaEmbedded returned error: %v", err)
	}

	if response.Mode != "standard" || response.Onboarding != "embedded_signup" {
		t.Fatalf("unexpected onboarding response %+v", response)
	}
	if response.PhoneNumber != "+2348012345678" || response.DisplayName != "Ada Stores" {
		t.Fatalf("unexpected connection details %+v", response)
	}
	if subscribedWABA != "waba-1" {
		t.Fatal("app was not subscribed to the customer WABA")
	}
	if registeredNumber != "999" || len(registeredPIN) != 6 {
		t.Fatalf("number was not registered with a six-digit pin: id=%q pin=%q", registeredNumber, registeredPIN)
	}

	credential, err := repo.GetCredential(context.Background(), response.ConnectionID, models.ChannelCredentialTypeAccessToken)
	if err != nil || credential == nil {
		t.Fatalf("expected a stored access token: %v", err)
	}
	if !crypto.IsEncrypted(credential.ValueEncrypted) {
		t.Fatal("expected the embedded signup token to be encrypted at rest")
	}
	if stored, err := service.decryptCredential(credential.ValueEncrypted); err != nil || stored != "EAAG-business-token" {
		t.Fatalf("unexpected stored token %q (%v)", stored, err)
	}

	status, err := service.MetaStatus(context.Background(), businessID)
	if err != nil {
		t.Fatalf("MetaStatus returned error: %v", err)
	}
	if !status.IsConnected || !status.EmbeddedSignupReady {
		t.Fatalf("unexpected status %+v", status)
	}
}

func TestConnectMetaEmbeddedCoexistenceSkipsRegistration(t *testing.T) {
	registerCalled := false
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v21.0/oauth/access_token":
			_, _ = w.Write([]byte(`{"access_token":"EAAG-business-token"}`))
		case r.URL.Path == "/v21.0/waba-1/subscribed_apps":
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.URL.Path == "/v21.0/999/register":
			registerCalled = true
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.URL.Path == "/v21.0/999":
			_, _ = w.Write([]byte(`{"id":"999","display_phone_number":"+234 801 234 5678","verified_name":"Ada Stores"}`))
		case strings.HasSuffix(r.URL.Path, "/message_templates"):
			// Template auto-create runs in the background after signup.
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"data":[]}`))
			} else {
				_, _ = w.Write([]byte(`{"id":"tpl-embed","status":"PENDING"}`))
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})

	repo := newMockRepository()
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.test")
	service.SetMetaApp("app-id", "config-id")

	response, err := service.ConnectMetaEmbedded(context.Background(), ConnectMetaEmbeddedRequest{
		BusinessID:    uuid.New(),
		Code:          "one-time-code",
		WABAID:        "waba-1",
		PhoneNumberID: "999",
		Mode:          "coexistence",
	})
	if err != nil {
		t.Fatalf("ConnectMetaEmbedded returned error: %v", err)
	}
	if registerCalled {
		t.Fatal("coexistence numbers must not be registered again")
	}
	if response.Mode != "coexistence" {
		t.Fatalf("unexpected mode %q", response.Mode)
	}
}

func TestRefreshExpiringMetaTokensRenewsToken(t *testing.T) {
	var exchanged string
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v21.0/oauth/access_token" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		exchanged = r.URL.Query().Get("fb_exchange_token")
		_, _ = w.Write([]byte(`{"access_token":"EAAG-renewed-token","token_type":"bearer","expires_in":5184000}`))
	})

	repo := newMockRepository()
	conn := seedMetaConnection(t, repo, "999")
	expiresAt := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	conn.Metadata = models.JSONB(fmt.Sprintf(`{"token_state":"ok","token_expires_at":%q}`, expiresAt))
	if err := repo.UpdateConnection(context.Background(), conn); err != nil {
		t.Fatalf("seed metadata: %v", err)
	}

	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")
	service.SetMetaApp("app-id", "config-id")

	refreshed, failed := service.RefreshExpiringMetaTokens(context.Background())
	if refreshed != 1 || failed != 0 {
		t.Fatalf("unexpected result refreshed=%d failed=%d", refreshed, failed)
	}
	if exchanged != "EAAG-test-token" {
		t.Fatalf("refreshed with %q instead of the stored token", exchanged)
	}

	credential, err := repo.GetCredential(context.Background(), conn.ID, models.ChannelCredentialTypeAccessToken)
	if err != nil || credential == nil {
		t.Fatalf("expected stored credential: %v", err)
	}
	if !crypto.IsEncrypted(credential.ValueEncrypted) {
		t.Fatal("refreshed credential must be encrypted at rest")
	}
	if stored, err := service.decryptCredential(credential.ValueEncrypted); err != nil || stored != "EAAG-renewed-token" {
		t.Fatalf("credential was not replaced: %q (%v)", stored, err)
	}

	updated, err := repo.ByID(context.Background(), conn.ID)
	if err != nil || updated == nil {
		t.Fatalf("expected updated connection: %v", err)
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(updated.Metadata), &metadata); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	if metadata["needs_reconnect"] == true || metadata["token_state"] != "ok" {
		t.Fatalf("unexpected metadata %v", metadata)
	}
	renewed, _ := metadata["token_expires_at"].(string)
	expiry, err := time.Parse(time.RFC3339, renewed)
	if err != nil || expiry.Before(time.Now().Add(30*24*time.Hour)) {
		t.Fatalf("expiry was not extended: %q (%v)", renewed, err)
	}
}

func TestRefreshFailureMarksConnectionForReconnect(t *testing.T) {
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Session has expired","type":"OAuthException","code":190}}`))
	})

	repo := newMockRepository()
	conn := seedMetaConnection(t, repo, "999")
	conn.Metadata = models.JSONB(fmt.Sprintf(`{"token_expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
	_ = repo.UpdateConnection(context.Background(), conn)

	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")
	service.SetMetaApp("app-id", "config-id")

	refreshed, failed := service.RefreshExpiringMetaTokens(context.Background())
	if refreshed != 0 || failed != 1 {
		t.Fatalf("unexpected result refreshed=%d failed=%d", refreshed, failed)
	}

	status, err := service.MetaStatus(context.Background(), conn.BusinessID)
	if err != nil {
		t.Fatalf("MetaStatus returned error: %v", err)
	}
	if !status.NeedsReconnect || status.TokenState != "expired" {
		t.Fatalf("connection was not marked for reconnect: %+v", status)
	}

	// A second pass must not hammer Meta for a token that needs a human.
	if refreshed, failed := service.RefreshExpiringMetaTokens(context.Background()); refreshed != 0 || failed != 0 {
		t.Fatalf("expired connections should be skipped: refreshed=%d failed=%d", refreshed, failed)
	}
}

func TestSendMessageSendsInteractiveButtons(t *testing.T) {
	var body map[string]any
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.IBTN"}]}`))
	})

	repo := newMockRepository()
	connection := seedMetaConnection(t, repo, "123456")
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	delivery, err := service.SendMessage(context.Background(), SendMessageRequest{
		ConnectionID: connection.ID,
		Recipient:    "+234 801 234 5678",
		Interactive: &meta.InteractiveMessage{
			Type: "buttons",
			Body: "What would you like to do?",
			Buttons: []meta.InteractiveButton{
				{ID: "track", Title: "Track order"},
			},
		},
	})
	if err != nil {
		t.Fatalf("SendMessage returned error: %v", err)
	}
	if body["type"] != "interactive" {
		t.Fatalf("expected interactive payload, got %v", body["type"])
	}
	if delivery.ProviderMessageID != "wamid.IBTN" {
		t.Errorf("unexpected provider message id %q", delivery.ProviderMessageID)
	}
	if delivery.Text != "What would you like to do?" {
		t.Errorf("delivery should carry the interactive body, got %q", delivery.Text)
	}
}

func TestMetaStatusReportsEmbeddedSignupNotReadyWithoutConfigID(t *testing.T) {
	repo := newMockRepository()
	service := newTestService(repo, nil, meta.NewClient(nil))
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")
	service.SetMetaApp("app-id", "")

	status, err := service.MetaStatus(context.Background(), uuid.New())
	if err != nil {
		t.Fatalf("MetaStatus returned error: %v", err)
	}
	if status.EmbeddedSignupReady {
		t.Fatal("embedded signup must not report ready without a configuration id")
	}
	if status.EmbeddedSignupConfigID != "" {
		t.Errorf("unexpected config id %q", status.EmbeddedSignupConfigID)
	}
}

func TestMetaConnectionsAreIsolatedPerBusiness(t *testing.T) {
	type call struct {
		path string
		auth string
	}
	var calls []call
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, call{path: r.URL.Path, auth: r.Header.Get("Authorization")})
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.ISO"}]}`))
	})

	repo := newMockRepository()
	businessA := seedMetaConnection(t, repo, "111")
	businessB := seedMetaConnection(t, repo, "222")
	repo.credentials[businessA.ID].ValueEncrypted = "EAAG-token-a"
	repo.credentials[businessB.ID].ValueEncrypted = "EAAG-token-b"

	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	if _, err := service.SendMessage(context.Background(), SendMessageRequest{
		ConnectionID: businessA.ID,
		Recipient:    "+2348012345678",
		Text:         "for A",
	}); err != nil {
		t.Fatalf("send for A: %v", err)
	}
	if _, err := service.SendMessage(context.Background(), SendMessageRequest{
		ConnectionID: businessB.ID,
		Recipient:    "+2348012345678",
		Text:         "for B",
	}); err != nil {
		t.Fatalf("send for B: %v", err)
	}

	if len(calls) != 2 {
		t.Fatalf("expected two outbound calls, got %d", len(calls))
	}
	if calls[0].path != "/v21.0/111/messages" || calls[0].auth != "Bearer EAAG-token-a" {
		t.Errorf("business A used the wrong number/token: %+v", calls[0])
	}
	if calls[1].path != "/v21.0/222/messages" || calls[1].auth != "Bearer EAAG-token-b" {
		t.Errorf("business B used the wrong number/token: %+v", calls[1])
	}

	var inboundBusiness uuid.UUID
	service.SetInboundHook(func(ctx context.Context, message *NormalizedInboundMessage) error {
		inboundBusiness = message.BusinessID
		return nil
	})
	if _, err := service.ProcessMetaWebhook(context.Background(), textWebhookPayload("222", "2348099999999", "wamid.ISO-IN", "hello B")); err != nil {
		t.Fatalf("inbound webhook: %v", err)
	}
	if inboundBusiness != businessB.BusinessID {
		t.Errorf("inbound message routed to %s instead of business B %s", inboundBusiness, businessB.BusinessID)
	}

	if err := service.DisconnectMeta(context.Background(), businessA.BusinessID); err != nil {
		t.Fatalf("disconnect A: %v", err)
	}
	remaining, err := repo.ByBusinessAndProvider(context.Background(), businessB.BusinessID, ProviderMetaCloud)
	if err != nil || remaining == nil {
		t.Fatalf("disconnecting business A removed business B's connection: %v", err)
	}
}

func TestSendMetaMessageMarksExpiredTokenForReconnect(t *testing.T) {
	client := newMetaClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Access token has expired","type":"OAuthException","code":190}}`))
	})

	repo := newMockRepository()
	conn := seedMetaConnection(t, repo, "999")
	service := newTestService(repo, nil, client)
	service.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "")

	_, err := service.SendMessage(context.Background(), SendMessageRequest{
		ConnectionID: conn.ID,
		Recipient:    "+2348012345678",
		Text:         "hello",
	})
	if err == nil {
		t.Fatal("expected an error when the token has expired")
	}

	status, statusErr := service.MetaStatus(context.Background(), conn.BusinessID)
	if statusErr != nil {
		t.Fatalf("MetaStatus returned error: %v", statusErr)
	}
	if !status.NeedsReconnect {
		t.Fatalf("send failure did not mark the connection: %+v", status)
	}
}
