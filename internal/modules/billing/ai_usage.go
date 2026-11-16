package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
)

// RecordAIUsage is the bridge between the AI abstraction and the central
// billing engine. It only records usage the provider actually returned.
func (s *Service) RecordAIUsage(ctx context.Context, businessID uuid.UUID, response ai.Response, occurredAt time.Time) error {
	if response.Usage.InputTokens == 0 && response.Usage.OutputTokens == 0 && response.Usage.ImageCount == 0 {
		return fmt.Errorf("the AI provider did not return billable usage metadata")
	}
	if response.Provider == "" || response.Model == "" {
		return fmt.Errorf("the AI provider did not identify the provider and model")
	}
	reference := strings.TrimSpace(response.RequestID)
	if reference == "" {
		reference = uuid.NewString()
	}
	serviceKey := DefaultServiceAI
	quantity := int64(1)
	if response.Usage.ImageCount > 0 {
		serviceKey = DefaultServiceAIImage
		quantity = response.Usage.ImageCount
	}
	_, err := s.RecordUsage(ctx, UsageInput{
		BusinessID: businessID, ServiceKey: serviceKey, Provider: response.Provider,
		ProviderReference: reference, Model: response.Model, Quantity: quantity,
		Unit: "request", InputTokens: response.Usage.InputTokens, OutputTokens: response.Usage.OutputTokens,
		CachedTokens: response.Usage.CachedInputTokens, IdempotencyKey: "ai_" + response.Provider + "_" + reference,
		RelatedEntityType: "ai_request", RelatedEntityID: reference, OccurredAt: occurredAt,
		Metadata: map[string]any{"reasoning_tokens": response.Usage.ReasoningTokens},
	})
	return err
}
