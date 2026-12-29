package whatsapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func (m *mockRepository) MetaUserCredentials(ctx context.Context) ([]models.ChannelCredential, error) {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	var out []models.ChannelCredential
	for _, c := range m.credentials {
		if c.CredentialType == models.ChannelCredentialTypeMetaUserID {
			out = append(out, *c)
		}
	}
	return out, nil
}

func (m *mockRepository) HardDeleteConnection(ctx context.Context, connectionID uuid.UUID) error {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	if _, ok := m.connections[connectionID]; !ok {
		return fmt.Errorf("connection not found")
	}
	delete(m.connections, connectionID)
	delete(m.credentials, connectionID)
	return nil
}

func (m *mockRepository) CreateOrGetActiveMetaDeletion(ctx context.Context, req *models.MetaDataDeletionRequest) (*models.MetaDataDeletionRequest, error) {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	for _, existing := range m.metaDeletionRequests {
		if existing.ProviderUserHash == req.ProviderUserHash &&
			(existing.Status == metaDeletionStatusReceived || existing.Status == metaDeletionStatusProcessing) {
			copyExisting := *existing
			return &copyExisting, nil
		}
	}
	copyReq := *req
	m.metaDeletionRequests[req.ConfirmationCode] = &copyReq
	return nil, nil
}

func (m *mockRepository) UpdateMetaDeletionRequest(ctx context.Context, req *models.MetaDataDeletionRequest) error {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	copyReq := *req
	m.metaDeletionRequests[req.ConfirmationCode] = &copyReq
	return nil
}

func (m *mockRepository) MetaDeletionRequestByCode(ctx context.Context, code string) (*models.MetaDataDeletionRequest, error) {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	if req, ok := m.metaDeletionRequests[code]; ok {
		copyReq := *req
		return &copyReq, nil
	}
	return nil, nil
}

func (m *mockRepository) MetaDeletionRequestsByHash(ctx context.Context, hash string) ([]models.MetaDataDeletionRequest, error) {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	var out []models.MetaDataDeletionRequest
	for _, req := range m.metaDeletionRequests {
		if req.ProviderUserHash == hash {
			out = append(out, *req)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ConfirmationCode > out[j].ConfirmationCode
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (m *mockRepository) ListDueMetaDeletionRequests(ctx context.Context, now time.Time, limit, maxAttempts int) ([]models.MetaDataDeletionRequest, error) {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	staleBefore := now.Add(-15 * time.Minute)
	var out []models.MetaDataDeletionRequest
	for _, req := range m.metaDeletionRequests {
		due := req.Status == metaDeletionStatusReceived ||
			(req.Status == metaDeletionStatusFailed && req.Attempts < maxAttempts &&
				(req.NextAttemptAt == nil || !now.Before(*req.NextAttemptAt))) ||
			(req.Status == metaDeletionStatusProcessing && req.UpdatedAt.Before(staleBefore))
		if due {
			out = append(out, *req)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *mockRepository) ClaimDueMetaDeletionRequest(ctx context.Context, id uuid.UUID, now time.Time, maxAttempts int) (*models.MetaDataDeletionRequest, error) {
	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	for _, req := range m.metaDeletionRequests {
		if req.ID != id {
			continue
		}
		staleBefore := now.Add(-15 * time.Minute)
		eligible := req.Status == metaDeletionStatusReceived ||
			(req.Status == metaDeletionStatusFailed && req.Attempts < maxAttempts &&
				(req.NextAttemptAt == nil || !now.Before(*req.NextAttemptAt))) ||
			(req.Status == metaDeletionStatusProcessing && req.UpdatedAt.Before(staleBefore))
		if !eligible {
			return nil, nil
		}
		req.Status = metaDeletionStatusProcessing
		req.Attempts++
		req.UpdatedAt = now
		req.LastError = ""
		copyReq := *req
		return &copyReq, nil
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

func addMetaConnection(t *testing.T, svc *Service, repo *mockRepository, metaUserID string) *models.ChannelConnection {
	t.Helper()
	conn := &models.ChannelConnection{
		ID: uuid.New(), BusinessID: uuid.New(), ChannelType: models.ChannelTypeWhatsApp,
		Provider: ProviderMetaCloud, PhoneNumber: "+23480000000" + metaUserID[len(metaUserID)-1:],
		Status: models.ChannelConnectionStatusConnected,
	}
	if err := repo.CreateConnection(context.Background(), conn); err != nil {
		t.Fatalf("create connection: %v", err)
	}
	if err := svc.storeMetaUserID(context.Background(), conn.ID, metaUserID); err != nil {
		t.Fatalf("store meta user id: %v", err)
	}
	return conn
}

func TestMetaDeletionSubmitsThenProcessesInBackground(t *testing.T) {
	svc, repo := newMetaDeletionTestService(t)
	ctx := context.Background()
	conn := addMetaConnection(t, svc, repo, "fb-user-1")
	other := addMetaConnection(t, svc, repo, "fb-user-2")

	signed := buildMetaSignedRequest(testAppSecret, "fb-user-1", time.Now().Add(time.Hour))
	result, err := svc.SubmitMetaDeletion(ctx, signed)
	if err != nil {
		t.Fatalf("submit meta deletion: %v", err)
	}
	if result.ConfirmationCode == "" || result.URL != "https://biztika.example/data-deletion/status/"+result.ConfirmationCode {
		t.Fatalf("unexpected result: %+v", result)
	}
	// The request is durable and pending; deletion happens in the worker.
	if _, ok := repo.connections[conn.ID]; !ok {
		t.Fatal("connection was deleted synchronously during callback")
	}
	status, err := svc.MetaDeletionStatusByCode(ctx, result.ConfirmationCode)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.Status != metaDeletionStatusReceived {
		t.Fatalf("status after submit = %q, want received", status.Status)
	}
	stored := repo.metaDeletionRequests[result.ConfirmationCode]
	if stored.ProviderUserCiphertext == "" || stored.ProviderUserCiphertext == "fb-user-1" {
		t.Fatal("provider user id must be stored encrypted, never in clear text")
	}

	now := time.Now().UTC()
	processed, err := svc.ProcessDueMetaDeletions(ctx, now, 10)
	if err != nil || processed != 1 {
		t.Fatalf("process meta deletions = %d, err = %v; want 1", processed, err)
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
	status, err = svc.MetaDeletionStatusByCode(ctx, result.ConfirmationCode)
	if err != nil {
		t.Fatalf("status after process: %v", err)
	}
	if status.Status != metaDeletionStatusCompleted || status.ProcessedAt == "" {
		t.Fatalf("status after process = %+v, want completed with processed_at", status)
	}
	stored = repo.metaDeletionRequests[result.ConfirmationCode]
	if stored.ProviderUserCiphertext != "" {
		t.Fatal("encrypted provider user id was not cleared after completion")
	}

	// Repeating the same callback is deduplicated and returns the same code.
	repeat, err := svc.SubmitMetaDeletion(ctx, signed)
	if err != nil {
		t.Fatalf("repeat submit: %v", err)
	}
	if repeat.ConfirmationCode != result.ConfirmationCode {
		t.Fatalf("repeat code = %q, want %q", repeat.ConfirmationCode, result.ConfirmationCode)
	}
	if _, ok := repo.connections[other.ID]; !ok {
		t.Fatal("repeat call deleted an unrelated connection")
	}

	// Reconnecting after deletion creates a fresh deletion request.
	reconnected := addMetaConnection(t, svc, repo, "fb-user-1")
	fresh, err := svc.SubmitMetaDeletion(ctx, signed)
	if err != nil {
		t.Fatalf("submit after reconnect: %v", err)
	}
	if fresh.ConfirmationCode == result.ConfirmationCode {
		t.Fatal("reconnected Meta user reused the terminal request code")
	}
	if processed, err = svc.ProcessDueMetaDeletions(ctx, now.Add(time.Minute), 10); err != nil || processed != 1 {
		t.Fatalf("process reconnect request = %d, err = %v", processed, err)
	}
	if _, ok := repo.connections[reconnected.ID]; ok {
		t.Fatal("reconnected connection was not deleted by the fresh request")
	}
}

func TestMetaDeletionDeduplicatesConcurrentRequests(t *testing.T) {
	svc, repo := newMetaDeletionTestService(t)
	ctx := context.Background()
	addMetaConnection(t, svc, repo, "fb-user-9")
	signed := buildMetaSignedRequest(testAppSecret, "fb-user-9", time.Now().Add(time.Hour))

	var wg sync.WaitGroup
	codes := make([]string, 6)
	errs := make([]error, 6)
	for i := 0; i < len(codes); i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			result, err := svc.SubmitMetaDeletion(ctx, signed)
			errs[index] = err
			if result != nil {
				codes[index] = result.ConfirmationCode
			}
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("concurrent submit %d failed: %v", i, errs[i])
		}
		if codes[i] == "" || codes[i] != codes[0] {
			t.Fatalf("concurrent codes = %v, want all %q", codes, codes[0])
		}
	}
	if len(repo.metaDeletionRequests) != 1 {
		t.Fatalf("concurrent requests created %d rows, want 1", len(repo.metaDeletionRequests))
	}
}

type failingDeleteRepo struct {
	*mockRepository
	fail bool
}

func (f *failingDeleteRepo) HardDeleteConnection(ctx context.Context, connectionID uuid.UUID) error {
	if f.fail {
		return errors.New("simulated provider failure")
	}
	return f.mockRepository.HardDeleteConnection(ctx, connectionID)
}

func TestMetaDeletionRetriesAfterFailure(t *testing.T) {
	repo := newMockRepository()
	wrapper := &failingDeleteRepo{mockRepository: repo, fail: true}
	svc := newTestService(wrapper, nil, (*meta.Client)(nil))
	svc.SetMetaConfig(testAppSecret, "verify-token", "v21.0", "", "https://api.biztika.example")
	svc.SetPublicWebURL("https://biztika.example")
	ctx := context.Background()
	conn := addMetaConnection(t, svc, repo, "fb-user-4")

	signed := buildMetaSignedRequest(testAppSecret, "fb-user-4", time.Now().Add(time.Hour))
	result, err := svc.SubmitMetaDeletion(ctx, signed)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	processed, err := svc.ProcessDueMetaDeletions(ctx, now, 10)
	if err == nil || processed != 0 {
		t.Fatalf("failing pass processed = %d, err = %v; want 0 and error", processed, err)
	}
	stored := repo.metaDeletionRequests[result.ConfirmationCode]
	if stored.Status != metaDeletionStatusFailed || stored.Attempts != 1 || stored.NextAttemptAt == nil {
		t.Fatalf("failed request not scheduled for retry: %+v", stored)
	}
	if _, ok := repo.connections[conn.ID]; !ok {
		t.Fatal("connection deleted despite failure")
	}
	if stored.ProviderUserCiphertext == "" {
		t.Fatal("provider user id ciphertext must be kept for retry")
	}

	// Before the retry time nothing is processed.
	processed, err = svc.ProcessDueMetaDeletions(ctx, now.Add(time.Minute), 10)
	if err != nil || processed != 0 {
		t.Fatalf("early retry processed = %d, err = %v; want 0", processed, err)
	}

	wrapper.fail = false
	processed, err = svc.ProcessDueMetaDeletions(ctx, stored.NextAttemptAt.UTC().Add(time.Second), 10)
	if err != nil || processed != 1 {
		t.Fatalf("retry processed = %d, err = %v; want 1", processed, err)
	}
	if _, ok := repo.connections[conn.ID]; ok {
		t.Fatal("connection still exists after successful retry")
	}
	stored = repo.metaDeletionRequests[result.ConfirmationCode]
	if stored.Status != metaDeletionStatusCompleted || stored.Attempts != 2 || stored.ProviderUserCiphertext != "" {
		t.Fatalf("unexpected completed request after retry: %+v", stored)
	}
}

func TestMetaDeletionRejectsBadSignatureAndExpired(t *testing.T) {
	svc, repo := newMetaDeletionTestService(t)
	ctx := context.Background()
	conn := addMetaConnection(t, svc, repo, "fb-user-3")

	tampered := buildMetaSignedRequest("wrong-secret", "fb-user-3", time.Now().Add(time.Hour))
	if _, err := svc.SubmitMetaDeletion(ctx, tampered); apperrors.KindOf(err) != apperrors.KindInvalid {
		t.Fatalf("bad signature error = %v, want invalid", err)
	}
	expired := buildMetaSignedRequest(testAppSecret, "fb-user-3", time.Now().Add(-time.Minute))
	if _, err := svc.SubmitMetaDeletion(ctx, expired); apperrors.KindOf(err) != apperrors.KindInvalid {
		t.Fatalf("expired request error = %v, want invalid", err)
	}
	if _, ok := repo.connections[conn.ID]; !ok {
		t.Fatal("connection was deleted despite invalid request")
	}
	if len(repo.metaDeletionRequests) != 0 {
		t.Fatal("invalid request created a deletion row")
	}
}

func TestMetaDeletionStatusUnknownAndNoSecrets(t *testing.T) {
	svc, _ := newMetaDeletionTestService(t)
	ctx := context.Background()
	if _, err := svc.MetaDeletionStatusByCode(ctx, "DOESNOTEXIST"); apperrors.KindOf(err) != apperrors.KindNotFound {
		t.Fatalf("unknown code error = %v, want not found", err)
	}
	if _, err := svc.MetaDeletionStatusByCode(ctx, ""); apperrors.KindOf(err) != apperrors.KindInvalid {
		t.Fatalf("empty code error = %v, want invalid", err)
	}
}
