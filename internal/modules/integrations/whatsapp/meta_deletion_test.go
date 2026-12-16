package whatsapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
)

func (m *mockRepository) MetaUserCredentials(ctx context.Context) ([]models.ChannelCredential, error) {
	var out []models.ChannelCredential
	for _, c := range m.credentials {
		if c.CredentialType == models.ChannelCredentialTypeMetaUserID {
			out = append(out, *c)
		}
	}
	return out, nil
}

func (m *mockRepository) HardDeleteConnection(ctx context.Context, connectionID uuid.UUID) error {
	if _, ok := m.connections[connectionID]; !ok {
		return fmt.Errorf("connection not found")
	}
	delete(m.connections, connectionID)
	delete(m.credentials, connectionID)
	return nil
}

func (m *mockRepository) CreateMetaDeletionRequest(ctx context.Context, req *models.MetaDataDeletionRequest) error {
	copy := *req
	m.metaDeletionRequests[req.ConfirmationCode] = &copy
	return nil
}

func (m *mockRepository) UpdateMetaDeletionRequest(ctx context.Context, req *models.MetaDataDeletionRequest) error {
	copy := *req
	m.metaDeletionRequests[req.ConfirmationCode] = &copy
	return nil
}

func (m *mockRepository) MetaDeletionRequestByCode(ctx context.Context, code string) (*models.MetaDataDeletionRequest, error) {
	if req, ok := m.metaDeletionRequests[code]; ok {
		copy := *req
		return &copy, nil
	}
	return nil, nil
}

func buildMetaSignedRequest(secret, userID string, expires time.Time) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(
		`{"algorithm":"HMAC-SHA256","user_id":%q,"issued_at":%d,"expires":%d}`,
		userID, time.Now().Unix(), expires.Unix(),
	)))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) + "." + payload
}

func newMetaDeletionTestService(t *testing.T) (*Service, *mockRepository) {
	t.Helper()
	repo := newMockRepository()
	svc := newTestService(repo, nil, (*meta.Client)(nil))
	svc.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.example")
	svc.SetPublicWebURL("https://biztika.example")
	return svc, repo
}

func TestMetaDeletionHardDeletesMatchingConnection(t *testing.T) {
	svc, repo := newMetaDeletionTestService(t)
	ctx := context.Background()

	conn := &models.ChannelConnection{
		ID: uuid.New(), BusinessID: uuid.New(), ChannelType: models.ChannelTypeWhatsApp,
		Provider: ProviderMetaCloud, PhoneNumber: "+2348000000001",
		Status: models.ChannelConnectionStatusConnected,
	}
	other := &models.ChannelConnection{
		ID: uuid.New(), BusinessID: uuid.New(), ChannelType: models.ChannelTypeWhatsApp,
		Provider: ProviderMetaCloud, PhoneNumber: "+2348000000002",
		Status: models.ChannelConnectionStatusConnected,
	}
	if err := repo.CreateConnection(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateConnection(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := svc.storeMetaUserID(ctx, conn.ID, "fb-user-1"); err != nil {
		t.Fatalf("store meta user id: %v", err)
	}
	if err := svc.storeMetaUserID(ctx, other.ID, "fb-user-2"); err != nil {
		t.Fatalf("store other meta user id: %v", err)
	}

	signed := buildMetaSignedRequest(testAppSecret, "fb-user-1", time.Now().Add(time.Hour))
	result, err := svc.HandleMetaDeletion(ctx, signed)
	if err != nil {
		t.Fatalf("handle meta deletion: %v", err)
	}
	if result.ConfirmationCode == "" || result.URL != "https://biztika.example/data-deletion/status?code="+result.ConfirmationCode {
		t.Fatalf("unexpected result: %+v", result)
	}
	if _, ok := repo.connections[conn.ID]; ok {
		t.Fatal("matching connection was not deleted")
	}
	if _, ok := repo.credentials[conn.ID]; ok {
		t.Fatal("matching credentials were not deleted")
	}
	if _, ok := repo.connections[other.ID]; !ok {
		t.Fatal("unrelated connection was deleted")
	}

	status, err := svc.MetaDeletionStatusByCode(ctx, result.ConfirmationCode)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.Status != metaDeletionStatusCompleted {
		t.Fatalf("status = %q, want completed", status.Status)
	}

	// Repeating the same callback must be safe and must not touch other businesses.
	repeat, err := svc.HandleMetaDeletion(ctx, signed)
	if err != nil {
		t.Fatalf("repeat deletion: %v", err)
	}
	if repeat.ConfirmationCode == "" || repeat.ConfirmationCode == result.ConfirmationCode {
		t.Fatalf("unexpected repeat result: %+v", repeat)
	}
	if _, ok := repo.connections[other.ID]; !ok {
		t.Fatal("repeat call deleted an unrelated connection")
	}
}

func TestMetaDeletionRejectsBadSignature(t *testing.T) {
	svc, repo := newMetaDeletionTestService(t)
	ctx := context.Background()
	conn := &models.ChannelConnection{
		ID: uuid.New(), BusinessID: uuid.New(), ChannelType: models.ChannelTypeWhatsApp,
		Provider: ProviderMetaCloud, PhoneNumber: "+2348000000003",
		Status: models.ChannelConnectionStatusConnected,
	}
	if err := repo.CreateConnection(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := svc.storeMetaUserID(ctx, conn.ID, "fb-user-3"); err != nil {
		t.Fatal(err)
	}

	tampered := buildMetaSignedRequest("wrong-secret", "fb-user-3", time.Now().Add(time.Hour))
	if _, err := svc.HandleMetaDeletion(ctx, tampered); err == nil {
		t.Fatal("expected bad signature to be rejected")
	}
	if _, ok := repo.connections[conn.ID]; !ok {
		t.Fatal("connection was deleted despite bad signature")
	}

	expired := buildMetaSignedRequest(testAppSecret, "fb-user-3", time.Now().Add(-time.Minute))
	if _, err := svc.HandleMetaDeletion(ctx, expired); err == nil {
		t.Fatal("expected expired signed request to be rejected")
	}
	if _, ok := repo.connections[conn.ID]; !ok {
		t.Fatal("connection was deleted despite expired request")
	}
}
