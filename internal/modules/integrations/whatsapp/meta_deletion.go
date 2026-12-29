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
	"net/url"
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
// carries "user_id", the app-scoped Facebook user ID.
//
// The callback records a durable request row and answers immediately with
// {url, confirmation_code}. A background worker claims the row, decrypts the
// stored provider user ID (kept encrypted only until the request reaches a
// terminal status), hard-deletes every matching Meta WhatsApp connection and
// its encrypted credentials, and records the outcome. The raw signed request
// is never stored; the audit row keeps a SHA-256 hash of the user ID.
//
// What this does not do: it does not delete the Biztika business workspace,
// staff accounts, customers, orders or conversations. Those belong to the
// business, not to the Facebook login, and are handled through the workspace
// deletion flow or the privacy@biztika.com process.

const (
	metaDeletionStatusReceived   = "received"
	metaDeletionStatusProcessing = "processing"
	metaDeletionStatusCompleted  = "completed"
	metaDeletionStatusNone       = "matched_none"
	metaDeletionStatusFailed     = "failed"

	// metaDeletionMaxAttempts bounds background retries before a request is
	// marked failed for manual follow-up.
	metaDeletionMaxAttempts = 5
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
	ProcessedAt      string `json:"processed_at,omitempty"`
}

// SetClock replaces the service clock for tests.
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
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
	path := "/data-deletion/status/" + url.PathEscape(code)
	base := strings.TrimRight(s.publicWebURL, "/")
	if base == "" {
		base = strings.TrimRight(s.publicBaseURL, "/")
	}
	if base == "" {
		return path
	}
	return base + path
}

// SubmitMetaDeletion verifies one Meta callback, records a durable request if
// no active or still-relevant request exists, and returns the confirmation
// code immediately. Deletion runs in the background worker.
func (s *Service) SubmitMetaDeletion(ctx context.Context, signedRequest string) (*MetaDeletionResult, error) {
	userID, err := s.ParseMetaSignedRequest(signedRequest)
	if err != nil {
		return nil, err
	}
	hash := hashMetaUserID(userID)

	existing, err := s.repository.MetaDeletionRequestsByHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		latest := existing[0]
		active := latest.Status == metaDeletionStatusReceived ||
			latest.Status == metaDeletionStatusProcessing ||
			(latest.Status == metaDeletionStatusFailed && latest.Attempts < metaDeletionMaxAttempts)
		if active {
			return &MetaDeletionResult{URL: s.MetaDeletionStatusURL(latest.ConfirmationCode), ConfirmationCode: latest.ConfirmationCode}, nil
		}
		// A terminal request stays the answer while no matching live
		// connection exists. If the user reconnected after deletion and Meta
		// sends a fresh callback, create a new deletion request.
		hasLive, err := s.hasMetaConnectionsForUser(ctx, userID)
		if err != nil {
			return nil, err
		}
		if !hasLive {
			return &MetaDeletionResult{URL: s.MetaDeletionStatusURL(latest.ConfirmationCode), ConfirmationCode: latest.ConfirmationCode}, nil
		}
	}

	ciphertext, err := s.encryptCredential(userID)
	if err != nil {
		return nil, fmt.Errorf("protect meta user id: %w", err)
	}
	code, err := newMetaConfirmationCode()
	if err != nil {
		return nil, fmt.Errorf("create confirmation code: %w", err)
	}
	now := s.now().UTC()
	req := &models.MetaDataDeletionRequest{
		ID: uuid.New(), ProviderUserHash: hash, ProviderUserCiphertext: ciphertext,
		ConfirmationCode: code, Status: metaDeletionStatusReceived, CreatedAt: now, UpdatedAt: now,
	}
	existingActive, err := s.repository.CreateOrGetActiveMetaDeletion(ctx, req)
	if err != nil {
		return nil, err
	}
	if existingActive != nil {
		return &MetaDeletionResult{
			URL:              s.MetaDeletionStatusURL(existingActive.ConfirmationCode),
			ConfirmationCode: existingActive.ConfirmationCode,
		}, nil
	}
	return &MetaDeletionResult{URL: s.MetaDeletionStatusURL(code), ConfirmationCode: code}, nil
}

// HandleMetaDeletion is kept as an alias for SubmitMetaDeletion.
func (s *Service) HandleMetaDeletion(ctx context.Context, signedRequest string) (*MetaDeletionResult, error) {
	return s.SubmitMetaDeletion(ctx, signedRequest)
}

func (s *Service) hasMetaConnectionsForUser(ctx context.Context, userID string) (bool, error) {
	credentials, err := s.repository.MetaUserCredentials(ctx)
	if err != nil {
		return false, err
	}
	checked := map[uuid.UUID]bool{}
	for _, cred := range credentials {
		if checked[cred.ConnectionID] {
			continue
		}
		checked[cred.ConnectionID] = true
		plain, decErr := s.decryptCredential(cred.ValueEncrypted)
		if decErr != nil || plain != userID {
			continue
		}
		conn, getErr := s.repository.ByID(ctx, cred.ConnectionID)
		if getErr != nil {
			return false, getErr
		}
		if conn != nil && conn.Provider == ProviderMetaCloud {
			return true, nil
		}
	}
	return false, nil
}

// ProcessDueMetaDeletions claims and processes due requests in the
// background worker. Safe to run on every instance: claims use row locks.
func (s *Service) ProcessDueMetaDeletions(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	due, err := s.repository.ListDueMetaDeletionRequests(ctx, now, limit, metaDeletionMaxAttempts)
	if err != nil {
		return 0, err
	}
	processed := 0
	var firstErr error
	for i := range due {
		claimed, claimErr := s.repository.ClaimDueMetaDeletionRequest(ctx, due[i].ID, now, metaDeletionMaxAttempts)
		if claimErr != nil {
			if firstErr == nil {
				firstErr = claimErr
			}
			continue
		}
		if claimed == nil {
			continue
		}
		if err := s.completeMetaDeletionRequest(ctx, claimed, now); err != nil {
			if s.logger != nil {
				s.logger.Error("meta deletion processing failed",
					"confirmation_code", claimed.ConfirmationCode,
					"attempts", claimed.Attempts,
					"error", err.Error(),
				)
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		processed++
	}
	return processed, firstErr
}

func (s *Service) completeMetaDeletionRequest(ctx context.Context, req *models.MetaDataDeletionRequest, now time.Time) error {
	req.UpdatedAt = now
	userID, err := s.decryptCredential(req.ProviderUserCiphertext)
	if err != nil || strings.TrimSpace(req.ProviderUserCiphertext) == "" {
		req.Status = metaDeletionStatusFailed
		req.ProviderUserCiphertext = ""
		req.NextAttemptAt = nil
		req.LastError = "provider identity could not be decoded"
		return s.repository.UpdateMetaDeletionRequest(ctx, req)
	}
	found, deleted, delErr := s.deleteMetaConnectionsForUser(ctx, userID)
	req.ConnectionsFound = found
	req.ConnectionsDeleted = deleted
	if delErr != nil {
		req.LastError = "one or more matching connections could not be deleted"
		if req.Attempts >= metaDeletionMaxAttempts {
			req.Status = metaDeletionStatusFailed
			req.NextAttemptAt = nil
			req.ProviderUserCiphertext = ""
		} else {
			req.Status = metaDeletionStatusFailed
			next := now.Add(metaRetryDelay(req.Attempts))
			req.NextAttemptAt = &next
		}
		if updErr := s.repository.UpdateMetaDeletionRequest(ctx, req); updErr != nil {
			return updErr
		}
		return delErr
	}
	if found == 0 {
		req.Status = metaDeletionStatusNone
	} else {
		req.Status = metaDeletionStatusCompleted
	}
	req.ProviderUserCiphertext = ""
	req.LastError = ""
	req.NextAttemptAt = nil
	req.ProcessedAt = &now
	return s.repository.UpdateMetaDeletionRequest(ctx, req)
}

func metaRetryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > 6 {
		attempts = 6
	}
	return time.Duration(1<<attempts) * time.Minute
}

// StartMetaDeletionWorker processes due Meta deletion requests until the
// context is cancelled.
func (s *Service) StartMetaDeletionWorker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := s.ProcessDueMetaDeletions(ctx, s.now().UTC(), 20); err != nil && s.logger != nil {
					s.logger.Error("meta deletion worker pass failed", "error", err.Error())
				}
			}
		}
	}()
}

// deleteMetaConnectionsForUser hard-deletes every live Meta connection
// whose stored meta_user_id credential matches userID. Matching decrypts
// in memory only; the plaintext ID is never logged.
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
	out := &MetaDeletionStatus{ConfirmationCode: req.ConfirmationCode, Status: req.Status}
	if !req.CreatedAt.IsZero() {
		out.ReceivedAt = req.CreatedAt.UTC().Format(time.RFC3339)
	}
	if req.ProcessedAt != nil {
		out.ProcessedAt = req.ProcessedAt.UTC().Format(time.RFC3339)
	}
	return out, nil
}
