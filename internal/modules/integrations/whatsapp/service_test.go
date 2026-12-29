package whatsapp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/twilio"
	"github.com/kuipid01/bizup/internal/platform/crypto"
)

func testTwilioSignature(fullURL string, formData map[string]string, secret string) string {
	keys := make([]string, 0, len(formData))
	for key := range formData {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	builder.WriteString(fullURL)
	for _, key := range keys {
		builder.WriteString(key)
		builder.WriteString(formData[key])
	}
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(builder.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// testCredentialKey is a fixed 32-byte AES key used only by tests.
const testCredentialKey = "a42f8d96a4d69243140b9449ffa3a7e692c3e51daad88ace12a685306fd5bd1c"

func newTestService(repo Repository, twilioClient *twilio.Client, metaClient *meta.Client) *Service {
	service := NewServiceWithClients(repo, twilioClient, metaClient)
	if enc, err := crypto.NewFromKeyString(testCredentialKey); err == nil {
		service.SetEncryptor(enc)
	}
	return service
}

func newTestTwilioService(repo Repository, client *twilio.Client) *Service {
	service := NewServiceWithTwilioClient(repo, client)
	if enc, err := crypto.NewFromKeyString(testCredentialKey); err == nil {
		service.SetEncryptor(enc)
	}
	return service
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

type mockRepository struct {
	metaMu               sync.Mutex
	connections          map[uuid.UUID]*models.ChannelConnection
	credentials          map[uuid.UUID]*models.ChannelCredential
	events               map[string]*models.ChannelWebhookEvent
	deliveries           []*models.ChannelMessageDelivery
	metaDeletionRequests map[string]*models.MetaDataDeletionRequest
}

func newMockRepository() *mockRepository {
	return &mockRepository{
		connections:          make(map[uuid.UUID]*models.ChannelConnection),
		credentials:          make(map[uuid.UUID]*models.ChannelCredential),
		events:               make(map[string]*models.ChannelWebhookEvent),
		deliveries:           make([]*models.ChannelMessageDelivery, 0),
		metaDeletionRequests: make(map[string]*models.MetaDataDeletionRequest),
	}
}

func (m *mockRepository) CreateConnection(ctx context.Context, connection *models.ChannelConnection) error {
	if connection.ID == uuid.Nil {
		connection.ID = uuid.New()
	}
	m.connections[connection.ID] = connection
	return nil
}

func (m *mockRepository) UpdateConnection(ctx context.Context, connection *models.ChannelConnection) error {
	m.connections[connection.ID] = connection
	return nil
}

func (m *mockRepository) ByBusinessAndProvider(ctx context.Context, businessID uuid.UUID, provider string) (*models.ChannelConnection, error) {
	for _, c := range m.connections {
		if c.BusinessID == businessID && c.Provider == provider {
			return c, nil
		}
	}
	return nil, nil
}

func (m *mockRepository) ListForBusiness(ctx context.Context, businessID uuid.UUID) ([]models.ChannelConnection, error) {
	var list []models.ChannelConnection
	for _, c := range m.connections {
		if c.BusinessID == businessID {
			list = append(list, *c)
		}
	}
	return list, nil
}

func (m *mockRepository) ListByProvider(ctx context.Context, provider string) ([]models.ChannelConnection, error) {
	var list []models.ChannelConnection
	for _, c := range m.connections {
		if c.Provider == provider {
			list = append(list, *c)
		}
	}
	return list, nil
}

func (m *mockRepository) ByID(ctx context.Context, connectionID uuid.UUID) (*models.ChannelConnection, error) {
	if c, ok := m.connections[connectionID]; ok {
		return c, nil
	}
	return nil, nil
}

func (m *mockRepository) ByPhoneNumber(ctx context.Context, phoneNumber string) (*models.ChannelConnection, error) {
	clean := twilio.CleanWhatsAppNumber(phoneNumber)
	for _, c := range m.connections {
		if c.PhoneNumber == clean || c.PhoneNumber == phoneNumber {
			return c, nil
		}
	}
	return nil, nil
}

func (m *mockRepository) ByPhoneNumberID(ctx context.Context, phoneNumberID string) (*models.ChannelConnection, error) {
	for _, c := range m.connections {
		if c.PhoneNumberID == phoneNumberID {
			return c, nil
		}
	}
	return nil, nil
}

func (m *mockRepository) DeleteConnection(ctx context.Context, connectionID uuid.UUID) error {
	delete(m.connections, connectionID)
	return nil
}

func (m *mockRepository) CreateCredential(ctx context.Context, credential *models.ChannelCredential) error {
	if credential.ID == uuid.Nil {
		credential.ID = uuid.New()
	}
	m.credentials[credential.ConnectionID] = credential
	return nil
}

func (m *mockRepository) UpdateCredential(ctx context.Context, credential *models.ChannelCredential) error {
	m.credentials[credential.ConnectionID] = credential
	return nil
}

func (m *mockRepository) GetCredential(ctx context.Context, connectionID uuid.UUID, credentialType models.ChannelCredentialType) (*models.ChannelCredential, error) {
	if c, ok := m.credentials[connectionID]; ok {
		return c, nil
	}
	return nil, nil
}

func (m *mockRepository) CreateWebhookEvent(ctx context.Context, event *models.ChannelWebhookEvent) error {
	m.events[event.ProviderMessageID] = event
	return nil
}

func (m *mockRepository) PersistInboundRecords(ctx context.Context, event *models.ChannelWebhookEvent, delivery *models.ChannelMessageDelivery, workPayload models.JSONB) (bool, error) {
	if _, exists := m.events[event.ProviderMessageID]; exists {
		return false, nil
	}
	m.events[event.ProviderMessageID] = event
	m.deliveries = append(m.deliveries, delivery)
	return true, nil
}

func (m *mockRepository) UpdateWebhookEventStatus(ctx context.Context, connectionID uuid.UUID, providerMessageID string, status models.ChannelWebhookEventStatus) error {
	if event := m.events[providerMessageID]; event != nil {
		event.Status = status
	}
	return nil
}

func (m *mockRepository) CreateDelivery(ctx context.Context, delivery *models.ChannelMessageDelivery) error {
	m.deliveries = append(m.deliveries, delivery)
	return nil
}

func (m *mockRepository) FindWebhookEventByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string) (*models.ChannelWebhookEvent, error) {
	if e, ok := m.events[providerMessageID]; ok {
		return e, nil
	}
	return nil, nil
}

func (m *mockRepository) DeliveryByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string) (*models.ChannelMessageDelivery, error) {
	for _, delivery := range m.deliveries {
		if delivery.ConnectionID == connectionID && delivery.ProviderMessageID == providerMessageID {
			return delivery, nil
		}
	}
	return nil, nil
}

func (m *mockRepository) UpdateDeliveryStatusByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string, status models.ChannelMessageDeliveryStatus, lastError string) error {
	for _, delivery := range m.deliveries {
		if delivery.ConnectionID == connectionID && delivery.ProviderMessageID == providerMessageID {
			delivery.Status = status
			delivery.LastError = lastError
		}
	}
	return nil
}

func newMockTwilioClient() *twilio.Client {
	mockTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		// Mock account verification response
		if r.Method == http.MethodGet {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(bytes.NewBufferString(`{
					"sid": "AC1234567890",
					"friendly_name": "Test Account",
					"status": "active"
				}`)),
			}, nil
		}
		// Mock send message response
		return &http.Response{
			StatusCode: http.StatusCreated,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(bytes.NewBufferString(`{
				"sid": "SM123456789",
				"status": "queued"
			}`)),
		}, nil
	})
	return twilio.NewClientWithBaseURL("https://api.twilio.com", &http.Client{Transport: mockTransport})
}

func TestConnectTwilio(t *testing.T) {
	repo := newMockRepository()
	client := newMockTwilioClient()
	svc := newTestTwilioService(repo, client)

	businessID := uuid.New()
	resp, err := svc.ConnectTwilio(context.Background(), ConnectTwilioRequest{
		BusinessID:     businessID,
		AccountSID:     "AC1234567890",
		AuthToken:      "super_secret_auth_token",
		PhoneNumber:    "+14155238886",
		DisplayName:    "Support WhatsApp",
		WebhookBaseURL: "https://api.biztika.app",
	})
	if err != nil {
		t.Fatalf("expected successful connect, got: %v", err)
	}

	if resp.Provider != ProviderTwilio {
		t.Errorf("expected provider %s, got %s", ProviderTwilio, resp.Provider)
	}
	if resp.PhoneNumber != "+14155238886" {
		t.Errorf("expected phone number +14155238886, got %s", resp.PhoneNumber)
	}
	if resp.Status != string(models.ChannelConnectionStatusConnected) {
		t.Errorf("expected status connected, got %s", resp.Status)
	}

	cred, err := repo.GetCredential(context.Background(), resp.ConnectionID, models.ChannelCredentialTypeAPIKey)
	if err != nil || cred == nil {
		t.Fatalf("expected credential to be stored")
	}
	if !crypto.IsEncrypted(cred.ValueEncrypted) {
		t.Errorf("expected the twilio credential to be encrypted at rest")
	}
	storedToken, err := svc.decryptCredential(cred.ValueEncrypted)
	if err != nil || storedToken != "super_secret_auth_token" {
		t.Errorf("stored token mismatch: %q (%v)", storedToken, err)
	}

	// Verify status endpoint
	status, err := svc.GetTwilioStatus(context.Background(), businessID)
	if err != nil {
		t.Fatalf("unexpected error getting status: %v", err)
	}
	if !status.IsConnected || status.PhoneNumber != "+14155238886" {
		t.Errorf("unexpected status response: %+v", status)
	}
}

func TestProcessTwilioWebhook(t *testing.T) {
	repo := newMockRepository()
	client := newMockTwilioClient()
	svc := newTestTwilioService(repo, client)
	svc.now = func() time.Time { return time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC) }

	businessID := uuid.New()
	connResp, _ := svc.ConnectTwilio(context.Background(), ConnectTwilioRequest{
		BusinessID:  businessID,
		AccountSID:  "AC1234567890",
		AuthToken:   "secret",
		PhoneNumber: "+14155238886",
	})

	formData := map[string]string{
		"MessageSid": "SM123456789",
		"From":       "whatsapp:+2348012345678",
		"To":         "whatsapp:+14155238886",
		"Body":       "Hello Biztika!",
	}

	signature := testTwilioSignature("https://api.biztika.app/webhook", formData, "secret")
	msg, err := svc.ProcessTwilioWebhook(context.Background(), connResp.ConnectionID, "https://api.biztika.app/webhook", formData, signature)
	if err != nil {
		t.Fatalf("unexpected webhook process error: %v", err)
	}

	if msg.ProviderMessageID != "SM123456789" {
		t.Errorf("expected MessageSid SM123456789, got %s", msg.ProviderMessageID)
	}
	if msg.From != "+2348012345678" {
		t.Errorf("expected From +2348012345678, got %s", msg.From)
	}
	if msg.Text != "Hello Biztika!" {
		t.Errorf("expected text 'Hello Biztika!', got %s", msg.Text)
	}

	// Verify deduplication
	secondMsg, err := svc.ProcessTwilioWebhook(context.Background(), connResp.ConnectionID, "https://api.biztika.app/webhook", formData, signature)
	if err != nil {
		t.Fatalf("duplicate webhook should not error: %v", err)
	}
	if secondMsg != nil {
		t.Errorf("duplicate message should return nil (already processed), got %+v", secondMsg)
	}
}

func TestProvisionManagedNumber(t *testing.T) {
	repo := newMockRepository()
	client := newMockTwilioClient()
	svc := newTestTwilioService(repo, client)
	svc.SetManagedConfig("AC_MASTER", "SECRET_MASTER", "+2348123456789")

	businessID := uuid.New()
	resp, err := svc.ProvisionManagedNumber(context.Background(), businessID, "Ada Fashion Store")
	if err != nil {
		t.Fatalf("unexpected provision error: %v", err)
	}

	if resp.Provider != ProviderBizUpManaged {
		t.Errorf("expected provider %s, got %s", ProviderBizUpManaged, resp.Provider)
	}
	if resp.PhoneNumber != "+2348123456789" {
		t.Errorf("expected phone +2348123456789, got %s", resp.PhoneNumber)
	}
	if !strings.Contains(resp.StoreLink, "wa.me/2348123456789") {
		t.Errorf("expected store link with wa.me/2348123456789, got %s", resp.StoreLink)
	}
	if resp.Status != "connected" {
		t.Errorf("expected status connected, got %s", resp.Status)
	}

	// Outbound send should work with managed connection
	delivery, err := svc.SendMessage(context.Background(), SendMessageRequest{
		ConnectionID: resp.ConnectionID,
		Recipient:    "+2348099887766",
		Text:         "Thanks for your order!",
	})
	if err != nil {
		t.Fatalf("send message via managed number error: %v", err)
	}
	if delivery.Status != models.ChannelMessageDeliveryStatusSent {
		t.Errorf("expected sent status, got %s", delivery.Status)
	}
}

func TestProcessTwilioWebhookInboundHook(t *testing.T) {
	repo := newMockRepository()
	client := newMockTwilioClient()
	svc := newTestTwilioService(repo, client)

	businessID := uuid.New()
	connResp, _ := svc.ConnectTwilio(context.Background(), ConnectTwilioRequest{
		BusinessID:  businessID,
		AccountSID:  "AC1234567890",
		AuthToken:   "secret",
		PhoneNumber: "+14155238886",
	})

	var hookCalled bool
	var capturedInbound *NormalizedInboundMessage
	svc.SetInboundHook(func(ctx context.Context, msg *NormalizedInboundMessage) error {
		hookCalled = true
		capturedInbound = msg
		return nil
	})

	formData := map[string]string{
		"MessageSid": "SM_INBOUND_999",
		"From":       "whatsapp:+2348011223344",
		"To":         "whatsapp:+14155238886",
		"Body":       "I want to buy 2 shoes",
	}

	// Incoming via unauthenticated webhook routed by connection ID
	signature := testTwilioSignature("https://api.biztika.app/webhook", formData, "secret")
	msg, err := svc.ProcessTwilioWebhook(context.Background(), connResp.ConnectionID, "https://api.biztika.app/webhook", formData, signature)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg == nil {
		t.Fatalf("expected message, got nil")
	}

	if !hookCalled {
		t.Fatalf("expected inbound hook to be called")
	}
	if capturedInbound.BusinessID != businessID {
		t.Errorf("expected business ID %s, got %s", businessID, capturedInbound.BusinessID)
	}
	if capturedInbound.Text != "I want to buy 2 shoes" {
		t.Errorf("expected text 'I want to buy 2 shoes', got %s", capturedInbound.Text)
	}
}

func TestProcessTwilioWebhook_RefRouting(t *testing.T) {
	repo := newMockRepository()
	client := newMockTwilioClient()
	svc := newTestTwilioService(repo, client)
	svc.SetManagedConfig("AC_MASTER", "SECRET_MASTER", "+2348123456789")

	// Business A and Business B share the same master number
	bizA := uuid.New()
	bizB := uuid.New()
	respA, _ := svc.ProvisionManagedNumber(context.Background(), bizA, "Ada Boutique")
	_, _ = svc.ProvisionManagedNumber(context.Background(), bizB, "Chidi Electronics")

	var routedBusinessID uuid.UUID
	svc.SetInboundHook(func(ctx context.Context, msg *NormalizedInboundMessage) error {
		routedBusinessID = msg.BusinessID
		return nil
	})

	// Customer clicks Ada Boutique's wa.me link with ref
	formData := map[string]string{
		"MessageSid": "SM_REF_123",
		"From":       "whatsapp:+2348099887766",
		"To":         "whatsapp:" + respA.PhoneNumber,
		"Body":       fmt.Sprintf("Hi, I want to order from Ada Boutique [ref:%s]", bizA.String()),
	}

	// Incoming on shared webhook URL (connectionID is uuid.Nil)
	signature := testTwilioSignature("https://api.biztika.app/webhook", formData, "SECRET_MASTER")
	msg, err := svc.ProcessTwilioWebhook(context.Background(), uuid.Nil, "https://api.biztika.app/webhook", formData, signature)
	if err != nil {
		t.Fatalf("webhook error: %v", err)
	}
	if msg == nil {
		t.Fatalf("expected processed message, got nil")
	}

	if routedBusinessID != bizA {
		t.Errorf("expected routed to Business A (%s), got %s", bizA, routedBusinessID)
	}
}
