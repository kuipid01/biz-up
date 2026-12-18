package analytics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	aiAnalysisWorkerTimeout = 6 * time.Minute
	aiAnalysisStaleAfter    = 8 * time.Minute
)

func (s *Service) BeginAIAnalysisStream(
	ctx context.Context,
	businessID uuid.UUID,
	userID uuid.UUID,
	requestID uuid.UUID,
	question string,
	params QueryParams,
) (*AIQuery, bool, error) {
	if businessID == uuid.Nil || userID == uuid.Nil || requestID == uuid.Nil {
		return nil, false, apperrors.Invalid(fmt.Errorf("business, user, and request identifiers are required"))
	}
	if err := s.requirePremiumAnalytics(ctx, businessID); err != nil {
		return nil, false, err
	}
	question = strings.TrimSpace(question)
	if question == "" {
		question = "Give me an executive briefing of how my business performed and what I should focus on next."
	}
	if len([]rune(question)) > 1000 {
		return nil, false, apperrors.Invalid(fmt.Errorf("question must be 1000 characters or fewer"))
	}
	_, window, currency, _, _, err := s.resolveContext(ctx, businessID, params)
	if err != nil {
		return nil, false, err
	}
	params.Currency = currency
	fingerprint, err := json.Marshal(struct {
		Question string      `json:"question"`
		Params   QueryParams `json:"params"`
	}{question, params})
	if err != nil {
		return nil, false, fmt.Errorf("encode analytics stream request: %w", err)
	}
	sum := sha256.Sum256(fingerprint)
	requestHash := hex.EncodeToString(sum[:])
	user := userID
	row := &AIQuery{
		ID: uuid.New(), BusinessID: businessID, UserID: &user, RequestID: &requestID,
		RequestHash: requestHash, Question: question,
		PeriodKey: window.LocalStart.Format("2006-01-02") + ".." + window.LocalEnd.AddDate(0, 0, -1).Format("2006-01-02"),
		Currency:  currency, ResponseJSON: models.JSONB(`{}`), Status: "pending",
		CreatedAt: s.now().UTC(), UpdatedAt: s.now().UTC(),
	}
	existing, created, err := s.repo.BeginAIQuery(ctx, row)
	if err != nil {
		return nil, false, fmt.Errorf("start analytics AI request: %w", err)
	}
	if existing.RequestHash != requestHash {
		return nil, false, apperrors.Conflict(fmt.Errorf("request_id was already used for a different analytics question"))
	}
	if !created && existing.Status == "pending" && s.now().UTC().Sub(existing.UpdatedAt) > aiAnalysisStaleAfter {
		payload := map[string]string{"message": "This analysis expired before it could finish. Submit a new question to retry."}
		_, appendErr := s.AppendAIAnalysisEvent(ctx, existing.ID, requestID, "analysis.error", payload, true)
		if appendErr != nil {
			return nil, false, appendErr
		}
		existing.Status = "failed"
	}
	return existing, created, nil
}

func (s *Service) AppendAIAnalysisEvent(
	ctx context.Context,
	queryID uuid.UUID,
	requestID uuid.UUID,
	eventType string,
	payload any,
	completed bool,
) (*AIAnalysisStreamEvent, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode analytics stream event %s: %w", eventType, err)
	}
	stored, err := s.repo.AppendAIQueryEvent(ctx, queryID, eventType, models.JSONB(encoded), completed)
	if err != nil {
		return nil, fmt.Errorf("persist analytics stream event %s: %w", eventType, err)
	}
	return &AIAnalysisStreamEvent{
		RequestID: requestID.String(), Sequence: stored.Sequence,
		EventType: stored.EventType, Payload: encoded, Completed: stored.Completed,
	}, nil
}
