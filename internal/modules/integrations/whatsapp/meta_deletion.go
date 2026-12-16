package whatsapp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Meta data deletion callback.
//
// Meta POSTs a form field named "signed_request": an HMAC-SHA256 signature
// over a base64url JSON payload, made with the Meta app secret. The payload
// carries "user_id", the app-scoped Facebook user ID. On a verified request
// we hard-delete every Meta WhatsApp connection bound to that user (the
// connection row and, by foreign key cascade, its encrypted credentials,
// webhook events and delivery rows), record an audit row keyed by a
// confirmation code, and answer with {url, confirmation_code} as Meta
// requires. The raw user ID and the raw signed request are never stored:
// the audit row keeps only a SHA-256 hash of the user ID.
//
// What this does not do: it does not delete the Biztika business workspace,
// staff accounts, customers, orders or conversations. Those belong to the
// business, not to the Facebook login, and are handled through the manual
// privacy@biztika.com process described on /data-deletion.

const (
	metaDeletionStatusReceived  = "received"
	metaDeletionStatusCompleted = "completed"
	metaDeletionStatusNone      = "matched_none"
	metaDeletionStatusFailed    = "failed"
)

// MetaDeletionResult is the JSON body Meta requires in reply.
type MetaDeletionResult struct {
	URL              string `json:"url"`
	ConfirmationCode string `json:"confirmation_code"`
}

// MetaDeletionStatus is the public status answer for one request.
type MetaDeletionStatus struct {
	ConfirmationCode string `json:"confirmation_code"`
	Status           string `json:"status"`
	ReceivedAt       string `json:"received_at,omitempty"`
}

// ParseMetaSignedRequest verifies a Meta signed_request and returns the
// app-scoped user ID it carries. It never logs the payload.
func (s *Service) ParseMetaSignedRequest(signedRequest string) (string, error) {
	if strings.TrimSpace(s.metaAppSecret) == "" {
		return "", apperrors.Unavailable(fmt.Errorf("meta app secret is not configured"))
	}
	encodedSig, payload, ok := strings.Cut(strings.TrimSpace(signedRequest), ".")
	if !ok || encodedSig == "" || payload == "" {
		return "", apperrors.Invalid(fmt.Errorf("malformed signed request"))
	}
	sig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	if err != nil {
		sig, err = base64.URLEncoding.DecodeString(encodedSig)
		if err != nil {
			return "", apperrors.Invalid(fmt.Errorf("malformed signed request signature"))
		}
	}
	mac := hmac.New(sha256.New, []byte(s.metaAppSecret))
	mac.Write([]byte(payload))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return "", apperrors.Invalid(fmt.Errorf("signed request verification failed"))
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(payload)
		if err != nil {
			return "", apperrors.Invalid(fmt.Errorf("malformed signed request payload"))
		}
	}
	var data struct {
		Algorithm string `json:"algorithm"`
		UserID    string `json:"user_id"`
		IssuedAt  int64  `json:"issued_at"`
		Expires   int64  `json:"expires"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", apperrors.Invalid(fmt.Errorf("malformed signed request payload"))
	}
	if !strings.EqualFold(data.Algorithm, "HMAC-SHA256") {
		return "", apperrors.Invalid(fmt.Errorf("unsupported signed request algorithm"))
	}
	if data.Expires > 0 && s.now().Unix() > data.Expires {
		return "", apperrors.Invalid(fmt.Errorf("signed request expired"))
	}
	if strings.TrimSpace(data.UserID) == "" {
		return "", apperrors.Invalid(fmt.Errorf("signed request has no user_id"))
	}
	return data.UserID, nil
}

func hashMetaUserID(userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(sum[:])
}

func newMetaConfirmationCode() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return strings.ToUpper(hex.EncodeToString(buf)), nil
}

// MetaDeletionStatusURL builds the public status link for one request.
func (s *Service) MetaDeletionStatusURL(code string) string {
	base := strings.TrimRight(s.publicWebURL, "/")
	if base == "" {
		base = strings.TrimRight(s.publicBaseURL, "/")
	}
	if base == "" {
		return "/data-deletion/status?code=" + code
	}
	return base + "/data-deletion/status?code=" + code
}

// HandleMetaDeletion processes one verified deletion request: it records
// the request, hard-deletes every matching Meta connection, marks the
// outcome, and returns the confirmation code Meta expects.
func (s *Service) HandleMetaDeletion(ctx context.Context, signedRequest string) (*MetaDeletionResult, error) {
	userID, err := s.ParseMetaSignedRequest(signedRequest)
	if err != nil {
		return nil, err
	}
	code, err := newMetaConfirmationCode()
	if err != nil {
		return nil, fmt.Errorf("create confirmation code: %w", err)
	}
	req := &models.MetaDataDeletionRequest{
		ID: uuid.New(), ProviderUserHash: hashMetaUserID(userID),
		ConfirmationCode: code, Status: metaDeletionStatusReceived,
	}
	if err := s.repository.CreateMetaDeletionRequest(ctx, req); err != nil {
		return nil, err
	}
	found, deleted, delErr := s.deleteMetaConnectionsForUser(ctx, userID)
	req.ConnectionsFound = found
	req.ConnectionsDeleted = deleted
	switch {
	case delErr != nil:
		req.Status = metaDeletionStatusFailed
	case found == 0:
		req.Status = metaDeletionStatusNone
	default:
		req.Status = metaDeletionStatusCompleted
	}
	if updErr := s.repository.UpdateMetaDeletionRequest(ctx, req); updErr != nil {
		return nil, updErr
	}
	if delErr != nil {
		return nil, delErr
	}
	return &MetaDeletionResult{URL: s.MetaDeletionStatusURL(code), ConfirmationCode: code}, nil
}

// deleteMetaConnectionsForUser hard-deletes every live Meta connection
// whose stored meta_user_id credential matches userID. Matching decrypts
// in memory only; the plaintext ID is never written anywhere.
func (s *Service) deleteMetaConnectionsForUser(ctx context.Context, userID string) (found, deleted int, err error) {
	credentials, err := s.repository.MetaUserCredentials(ctx)
	if err != nil {
		return 0, 0, err
	}
	seen := map[uuid.UUID]bool{}
	for _, cred := range credentials {
		plain, decErr := s.decryptCredential(cred.ValueEncrypted)
		if decErr != nil || plain != userID {
			continue
		}
		if seen[cred.ConnectionID] {
			continue
		}
		seen[cred.ConnectionID] = true
		conn, getErr := s.repository.ByID(ctx, cred.ConnectionID)
		if getErr != nil {
			return found, deleted, getErr
		}
		if conn == nil || conn.Provider != ProviderMetaCloud {
			continue
		}
		found++
		if delErr := s.repository.HardDeleteConnection(ctx, conn.ID); delErr != nil {
			if s.logger != nil {
				s.logger.Error("meta deletion: hard delete failed", "connection_id", conn.ID.String(), "error", delErr.Error())
			}
			continue
		}
		deleted++
	}
	if found > 0 && deleted < found {
		err = fmt.Errorf("meta deletion removed %d of %d matching connections", deleted, found)
	}
	return found, deleted, err
}

// MetaDeletionStatusByCode returns the public status for one request.
func (s *Service) MetaDeletionStatusByCode(ctx context.Context, code string) (*MetaDeletionStatus, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, apperrors.Invalid(fmt.Errorf("confirmation code is required"))
	}
	if len(code) > 64 {
		return nil, apperrors.Invalid(fmt.Errorf("confirmation code is too long"))
	}
	req, err := s.repository.MetaDeletionRequestByCode(ctx, code)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, apperrors.NotFound(fmt.Errorf("deletion request not found"))
	}
	status := req.Status
	if status == metaDeletionStatusReceived && time.Since(req.CreatedAt) > 0 {
		// A row still marked received means processing ended without the
		// final update (for example a restart). Do not claim completion.
		status = metaDeletionStatusNone
		if req.ConnectionsDeleted > 0 {
			status = metaDeletionStatusCompleted
		}
	}
	out := &MetaDeletionStatus{ConfirmationCode: req.ConfirmationCode, Status: status}
	if !req.CreatedAt.IsZero() {
		out.ReceivedAt = req.CreatedAt.UTC().Format(time.RFC3339)
	}
	return out, nil
}
