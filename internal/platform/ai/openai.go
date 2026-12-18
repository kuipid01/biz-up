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
	defaultOpenAIBaseURL = "https://api.openai.com/v1"
	defaultOpenAIModel   = "gpt-4o-mini"
	maxOpenAIResponse    = 4 << 20
)

type OpenAIConfig struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTPClient *http.Client
}

type OpenAI struct {
	apiKey  string
	model   string
	baseURL string
	client  *http.Client
}

func NewOpenAI(config OpenAIConfig) (*OpenAI, error) {
	apiKey := strings.TrimSpace(config.APIKey)
	if apiKey == "" {
		return nil, ErrNotConfigured
	}
	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultOpenAIBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "https" && !(parsed.Scheme == "http" && isLoopback(parsed.Hostname()))) {
		return nil, fmt.Errorf("OPENAI_BASE_URL must be an HTTPS URL (HTTP is allowed for localhost)")
	}
	model := strings.TrimSpace(config.Model)
	if model == "" {
		model = defaultOpenAIModel
	}
	client := config.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	return &OpenAI{apiKey: apiKey, model: model, baseURL: baseURL, client: client}, nil
}

type openAIMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type openAIResponseFormat struct {
	Type       string         `json:"type"`
	JSONSchema map[string]any `json:"json_schema,omitempty"`
}

type openAIRequest struct {
	Model          string               `json:"model"`
	Messages       []openAIMessage      `json:"messages"`
	Temperature    float64              `json:"temperature,omitempty"`
	PromptCacheKey string               `json:"prompt_cache_key,omitempty"`
	ResponseFormat openAIResponseFormat `json:"response_format"`
}

type openAITextPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type openAIImagePart struct {
	Type     string `json:"type"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

// userContent sends a plain string when there are no images, so existing
// callers keep their request shape, and a part list when there are.
func userContent(req Request) json.RawMessage {
	if len(req.Images) == 0 {
		content, _ := json.Marshal(req.Prompt)
		return content
	}
	parts := make([]any, 0, len(req.Images)+1)
	parts = append(parts, openAITextPart{Type: "text", Text: req.Prompt})
	for _, image := range req.Images {
		part := openAIImagePart{Type: "image_url"}
		part.ImageURL.URL = "data:" + image.MIME + ";base64," + image.Data
		parts = append(parts, part)
	}
	content, _ := json.Marshal(parts)
	return content
}

type openAIResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int64 `json:"prompt_tokens"`
		CompletionTokens    int64 `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CompletionTokensDetails struct {
			ReasoningTokens int64 `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

// GenerateStructured uses OpenAI Structured Outputs and returns real token
// usage from the provider response.
func (o *OpenAI) GenerateStructured(ctx context.Context, req Request) (Response, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return Response{}, fmt.Errorf("prompt is required")
	}
	if len(req.Schema) == 0 {
		return Response{}, fmt.Errorf("response schema is required")
	}
	messages := make([]openAIMessage, 0, 2)
	if strings.TrimSpace(req.SystemInstruction) != "" {
		content, _ := json.Marshal(req.SystemInstruction)
		messages = append(messages, openAIMessage{Role: "system", Content: content})
	}
	messages = append(messages, openAIMessage{Role: "user", Content: userContent(req)})
	schema, _ := normalizeSchemaTypes(req.Schema, strings.ToLower).(map[string]any)
	if len(schema) == 0 {
		schema = req.Schema
	}
	payload := openAIRequest{
		Model: o.model, Messages: messages, Temperature: req.Temperature,
		PromptCacheKey: req.PromptCacheKey,
		ResponseFormat: openAIResponseFormat{Type: "json_schema", JSONSchema: map[string]any{
			"name": "structured_response", "strict": false, "schema": schema,
		}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Response{}, fmt.Errorf("encode OpenAI request: %w", err)
	}
	var (
		httpResponse *http.Response
		data         []byte
	)
	for attempt := 1; ; attempt++ {
		httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return Response{}, fmt.Errorf("build OpenAI request: %w", err)
		}
		httpRequest.Header.Set("Content-Type", "application/json")
		httpRequest.Header.Set("Accept", "application/json")
		httpRequest.Header.Set("Authorization", "Bearer "+o.apiKey)
		httpResponse, err = o.client.Do(httpRequest)
		if err != nil {
			return Response{}, fmt.Errorf("call OpenAI: %w", err)
		}
		data, err = io.ReadAll(io.LimitReader(httpResponse.Body, maxOpenAIResponse+1))
		httpResponse.Body.Close()
		if err != nil {
			return Response{}, fmt.Errorf("read OpenAI response: %w", err)
		}
		if !retryableStatus(httpResponse.StatusCode) || attempt == aiMaxAttempts {
			break
		}
		time.Sleep(retryDelay(attempt))
	}
	if len(data) > maxOpenAIResponse {
		return Response{}, fmt.Errorf("OpenAI response exceeded the size limit")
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
		return Response{}, fmt.Errorf("OpenAI request failed (%d): %s", httpResponse.StatusCode, truncateRunes(message, 300))
	}
	var decoded openAIResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return Response{}, fmt.Errorf("decode OpenAI response: %w", err)
	}
	if len(decoded.Choices) == 0 {
		return Response{}, fmt.Errorf("OpenAI returned no choices")
	}
	if reason := decoded.Choices[0].FinishReason; reason != "" && reason != "stop" {
		return Response{}, fmt.Errorf("OpenAI stopped before completing the response: %s", reason)
	}
	raw, err := extractJSON(decoded.Choices[0].Message.Content)
	if err != nil {
		return Response{}, fmt.Errorf("OpenAI returned invalid JSON: %w", err)
	}
	model := decoded.Model
	if model == "" {
		model = o.model
	}
	return Response{
		JSON: raw, Model: model, Provider: "openai", RequestID: decoded.ID,
		Usage: Usage{
			InputTokens: decoded.Usage.PromptTokens, OutputTokens: decoded.Usage.CompletionTokens,
			CachedInputTokens: decoded.Usage.PromptTokensDetails.CachedTokens,
			ReasoningTokens:   decoded.Usage.CompletionTokensDetails.ReasoningTokens,
		},
	}, nil
}
