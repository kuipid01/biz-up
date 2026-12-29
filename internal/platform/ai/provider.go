package ai

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// ErrNotConfigured is returned when no AI provider credentials are available.
var ErrNotConfigured = stderrors.New("AI provider is not configured")

// Image is an inline reference image for a vision-capable model. Data is the
// base64 payload without a data: prefix.
type Image struct {
	MIME string
	Data string
}

// Audio is an inline reference audio clip for a multimodal model. Data is the
// base64 payload without a data: prefix.
type Audio struct {
	MIME string
	Data string
}

// Request is the provider-neutral input for a structured generation task.
type Request struct {
	SystemInstruction string
	Prompt            string
	PromptCacheKey    string
	BusinessID        uuid.UUID
	// Images are attached to the user message. Adapters that cannot read
	// images may ignore them, but must still answer the prompt.
	Images []Image
	// Audio is attached to the user message for direct multimodal understanding.
	Audio       []Audio
	Schema      map[string]any
	Temperature float64
}

// Usage is the normalized billable usage reported by the provider. Providers
// that do not return usage leave it zero so billing can refuse to guess.
type Usage struct {
	InputTokens       int64
	OutputTokens      int64
	CachedInputTokens int64
	ReasoningTokens   int64
	ImageCount        int64
	ImageSize         string
	ImageQuality      string
}

// Response contains the model's JSON response and the model that produced it.
type Response struct {
	JSON      json.RawMessage
	Model     string
	Provider  string
	RequestID string
	Usage     Usage
}

// Provider generates JSON that conforms to a caller-supplied schema.
// Adapters can wrap Gemini, OpenAI, a local model, or a fake in tests without
// changing the modules that use structured AI output.
type Provider interface {
	GenerateStructured(context.Context, Request) (Response, error)
}

// Unavailable is the safe no-op provider used when AI is not configured.
type Unavailable struct{}

func (Unavailable) GenerateStructured(context.Context, Request) (Response, error) {
	return Response{}, ErrNotConfigured
}

// aiMaxAttempts bounds retries of transient provider failures: rate limits and
// 5xx spikes. Only refused responses are retried, never transport errors, so a
// request the provider may already have processed is not charged twice.
const aiMaxAttempts = 3

func retryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func retryDelay(attempt int) time.Duration {
	return time.Duration(attempt) * 700 * time.Millisecond
}

// normalizeSchemaTypes rewrites every JSON schema "type" value so each adapter
// receives the casing its API requires. OpenAI speaks lowercase JSON Schema;
// Gemini's responseSchema uses the protobuf enum names.
func normalizeSchemaTypes(value any, normalize func(string) string) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, entry := range typed {
			if key == "type" {
				if name, ok := entry.(string); ok {
					out[key] = normalize(name)
					continue
				}
			}
			out[key] = normalizeSchemaTypes(entry, normalize)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, entry := range typed {
			out[index] = normalizeSchemaTypes(entry, normalize)
		}
		return out
	default:
		return value
	}
}
