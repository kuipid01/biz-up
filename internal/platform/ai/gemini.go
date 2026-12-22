package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	defaultGeminiModel   = "gemini-3.8-flash"
	maxGeminiResponse    = 4 << 20
)

// GeminiConfig configures the Gemini generateContent adapter.
type GeminiConfig struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTPClient *http.Client
}

// Gemini calls the Gemini generateContent REST API using structured output.
type Gemini struct {
	apiKey  string
	model   string
	baseURL string
	client  *http.Client
}

// NewGemini creates a Gemini provider. A missing API key returns ErrNotConfigured.
func NewGemini(config GeminiConfig) (*Gemini, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" {
		return nil, ErrNotConfigured
	}

	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultGeminiBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "https" && !(parsed.Scheme == "http" && isLoopback(parsed.Hostname()))) {
		return nil, fmt.Errorf("GEMINI_BASE_URL must be an HTTPS URL (HTTP is allowed for localhost)")
	}

	model := strings.TrimSpace(config.Model)
	if model == "" {
		model = defaultGeminiModel
	}
	model = strings.TrimPrefix(model, "models/")
	if strings.ContainsAny(model, "/?#") {
		return nil, fmt.Errorf("GEMINI_MODEL contains invalid characters")
	}

	client := config.HTTPClient
	if client == nil {
		// A full email document is a long generation; 60s cut off healthy
		// requests whenever the model was under load.
		client = &http.Client{Timeout: 120 * time.Second}
	}

	return &Gemini{apiKey: apiKey, model: model, baseURL: baseURL, client: client}, nil
}

type geminiPart struct {
	Text       string            `json:"text,omitempty"`
	InlineData *geminiInlineData `json:"inline_data,omitempty"`
	Thought    bool              `json:"thought,omitempty"`
}

// geminiInlineData is base64 image content attached to a part.
type geminiInlineData struct {
	MIMEType string `json:"mime_type"`
	Data     string `json:"data"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiGenerationConfig struct {
	Temperature      float64               `json:"temperature,omitempty"`
	ResponseMIMEType string                `json:"responseMimeType"`
	ResponseSchema   map[string]any        `json:"responseSchema"`
	ThinkingConfig   *geminiThinkingConfig `json:"thinkingConfig,omitempty"`
}

type geminiThinkingConfig struct {
	ThinkingLevel string `json:"thinkingLevel"`
}

type geminiRequest struct {
	SystemInstruction *geminiContent         `json:"systemInstruction,omitempty"`
	Contents          []geminiContent        `json:"contents"`
	GenerationConfig  geminiGenerationConfig `json:"generationConfig"`
}

type geminiResponse struct {
	ResponseID string `json:"responseId"`
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata struct {
		PromptTokenCount        int64 `json:"promptTokenCount"`
		CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
		CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

// GenerateStructured asks Gemini for JSON matching req.Schema.
func (g *Gemini) GenerateStructured(ctx context.Context, req Request) (Response, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return Response{}, fmt.Errorf("prompt is required")
	}
	if len(req.Schema) == 0 {
		return Response{}, fmt.Errorf("response schema is required")
	}

	parts := make([]geminiPart, 0, len(req.Images)+1)
	parts = append(parts, geminiPart{Text: req.Prompt})
	for _, image := range req.Images {
		parts = append(parts, geminiPart{InlineData: &geminiInlineData{MIMEType: image.MIME, Data: image.Data}})
	}
	for _, audio := range req.Audio {
		parts = append(parts, geminiPart{InlineData: &geminiInlineData{MIMEType: audio.MIME, Data: audio.Data}})
	}
	schema, _ := normalizeSchemaTypes(req.Schema, strings.ToUpper).(map[string]any)
	if len(schema) == 0 {
		schema = req.Schema
	}
	payload := geminiRequest{
		Contents: []geminiContent{{Role: "user", Parts: parts}},
		GenerationConfig: geminiGenerationConfig{
			Temperature:      req.Temperature,
			ResponseMIMEType: "application/json",
			ResponseSchema:   schema,
			ThinkingConfig:   geminiThinkingConfigForModel(g.model),
		},
	}
	if instruction := strings.TrimSpace(req.SystemInstruction); instruction != "" {
		payload.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: instruction}}}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return Response{}, fmt.Errorf("encode Gemini request: %w", err)
	}
	endpoint := g.baseURL + "/models/" + url.PathEscape(g.model) + ":generateContent"
	var (
		httpResponse *http.Response
		data         []byte
	)
	for attempt := 1; ; attempt++ {
		httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return Response{}, fmt.Errorf("build Gemini request: %w", err)
		}
		httpRequest.Header.Set("Content-Type", "application/json")
		httpRequest.Header.Set("Accept", "application/json")
		httpRequest.Header.Set("x-goog-api-key", g.apiKey)

		httpResponse, err = g.client.Do(httpRequest)
		if err != nil {
			return Response{}, fmt.Errorf("call Gemini: %w", err)
		}
		data, err = io.ReadAll(io.LimitReader(httpResponse.Body, maxGeminiResponse+1))
		httpResponse.Body.Close()
		if err != nil {
			return Response{}, fmt.Errorf("read Gemini response: %w", err)
		}
		if !retryableStatus(httpResponse.StatusCode) || attempt == aiMaxAttempts {
			break
		}
		time.Sleep(retryDelay(attempt))
	}
	if len(data) > maxGeminiResponse {
		return Response{}, fmt.Errorf("Gemini response exceeded the size limit")
	}
	if httpResponse.StatusCode < http.StatusOK || httpResponse.StatusCode >= http.StatusMultipleChoices {
		var failure struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &failure)
		message := strings.TrimSpace(failure.Error.Message)
		if message == "" {
			message = http.StatusText(httpResponse.StatusCode)
		}
		return Response{}, fmt.Errorf("Gemini request failed (%d): %s", httpResponse.StatusCode, truncateRunes(message, 300))
	}

	var decoded geminiResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return Response{}, fmt.Errorf("decode Gemini response: %w", err)
	}
	if len(decoded.Candidates) == 0 {
		if reason := strings.TrimSpace(decoded.PromptFeedback.BlockReason); reason != "" {
			return Response{}, fmt.Errorf("Gemini blocked the prompt: %s", reason)
		}
		return Response{}, fmt.Errorf("Gemini returned no candidates")
	}
	if reason := decoded.Candidates[0].FinishReason; reason != "" && reason != "STOP" {
		return Response{}, fmt.Errorf("Gemini stopped before completing the response: %s", reason)
	}

	var text strings.Builder
	for _, part := range decoded.Candidates[0].Content.Parts {
		if !part.Thought {
			text.WriteString(part.Text)
		}
	}
	raw, err := extractJSON(text.String())
	if err != nil {
		return Response{}, fmt.Errorf("Gemini returned invalid JSON: %w", err)
	}

	return Response{
		JSON: raw, Model: g.model, Provider: "google", RequestID: decoded.ResponseID,
		Usage: Usage{
			InputTokens:       decoded.UsageMetadata.PromptTokenCount,
			OutputTokens:      decoded.UsageMetadata.CandidatesTokenCount,
			CachedInputTokens: decoded.UsageMetadata.CachedContentTokenCount,
			ReasoningTokens:   decoded.UsageMetadata.ThoughtsTokenCount,
		},
	}, nil
}

func extractJSON(value string) (json.RawMessage, error) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "```") {
		if newline := strings.IndexByte(value, '\n'); newline >= 0 {
			value = value[newline+1:]
		}
		value = strings.TrimSuffix(strings.TrimSpace(value), "```")
		value = strings.TrimSpace(value)
	}
	if !json.Valid([]byte(value)) {
		start := strings.IndexByte(value, '{')
		end := strings.LastIndexByte(value, '}')
		if start >= 0 && end > start {
			value = value[start : end+1]
		}
	}
	if !json.Valid([]byte(value)) {
		return nil, fmt.Errorf("response is not a JSON object")
	}
	return json.RawMessage(value), nil
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func geminiThinkingConfigForModel(model string) *geminiThinkingConfig {
	if strings.HasPrefix(model, "gemini-3") || strings.HasPrefix(model, "gemini-4") {
		return &geminiThinkingConfig{ThinkingLevel: "low"}
	}
	return nil
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
