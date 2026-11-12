package ai

import (
	"context"
	"encoding/json"
	stderrors "errors"
)

// ErrNotConfigured is returned when no AI provider credentials are available.
var ErrNotConfigured = stderrors.New("AI provider is not configured")

// Request is the provider-neutral input for a structured generation task.
type Request struct {
	SystemInstruction string
	Prompt            string
	Schema            map[string]any
	Temperature       float64
}

// Response contains the model's JSON response and the model that produced it.
type Response struct {
	JSON  json.RawMessage
	Model string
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
