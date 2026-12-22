package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeminiGenerateStructured(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/models/test-model:generateContent" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("missing Gemini API key header")
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		body := "{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"```json\\n{\\\"title\\\":\\\"Linen Shirt\\\"}\\n```\"}]},\"finishReason\":\"STOP\"}]}"
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	provider, err := NewGemini(GeminiConfig{
		APIKey:  "test-key",
		Model:   "test-model",
		BaseURL: server.URL,
	})
	if err != nil {
		t.Fatalf("NewGemini() error = %v", err)
	}
	response, err := provider.GenerateStructured(context.Background(), Request{
		SystemInstruction: "Return JSON",
		Prompt:            "White linen shirt",
		Schema:            map[string]any{"type": "OBJECT"},
		Temperature:       0.2,
	})
	if err != nil {
		t.Fatalf("GenerateStructured() error = %v", err)
	}
	if string(response.JSON) != `{"title":"Linen Shirt"}` {
		t.Fatalf("JSON = %s", response.JSON)
	}
	if response.Model != "test-model" {
		t.Fatalf("Model = %q", response.Model)
	}

	config, ok := captured["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("generationConfig missing from request")
	}
	if config["responseMimeType"] != "application/json" {
		t.Fatalf("responseMimeType = %v", config["responseMimeType"])
	}
	if config["responseSchema"] == nil {
		t.Fatalf("responseSchema missing from request")
	}
	if config["thinkingConfig"] != nil {
		t.Fatalf("thinkingConfig = %v, want omitted for legacy model", config["thinkingConfig"])
	}
	if captured["systemInstruction"] == nil {
		t.Fatalf("systemInstruction missing from request")
	}
}

func TestGeminiUsesLowThinkingForGemini3(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"title\":\"Shirt\"}"}]},"finishReason":"STOP"}]}`))
	}))
	defer server.Close()

	provider, err := NewGemini(GeminiConfig{
		APIKey:  "test-key",
		Model:   "gemini-3.8-flash",
		BaseURL: server.URL,
	})
	if err != nil {
		t.Fatalf("NewGemini() error = %v", err)
	}
	_, err = provider.GenerateStructured(context.Background(), Request{
		Prompt: "shirt",
		Schema: map[string]any{"type": "OBJECT"},
	})
	if err != nil {
		t.Fatalf("GenerateStructured() error = %v", err)
	}
	config, ok := captured["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("generationConfig missing from request")
	}
	thinking, ok := config["thinkingConfig"].(map[string]any)
	if !ok {
		t.Fatalf("thinkingConfig missing from request")
	}
	if thinking["thinkingLevel"] != "low" {
		t.Fatalf("thinkingLevel = %v, want low", thinking["thinkingLevel"])
	}
}

func TestGeminiRetriesTransientFailure(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"high demand"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"title\":\"Shirt\"}"}]},"finishReason":"STOP"}]}`))
	}))
	defer server.Close()

	provider, err := NewGemini(GeminiConfig{APIKey: "test-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewGemini() error = %v", err)
	}
	response, err := provider.GenerateStructured(context.Background(), Request{
		Prompt: "shirt",
		Schema: map[string]any{"type": "OBJECT"},
	})
	if err != nil {
		t.Fatalf("GenerateStructured() error = %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want the 503 retried once", attempts)
	}
	if string(response.JSON) != `{"title":"Shirt"}` {
		t.Fatalf("JSON = %s", response.JSON)
	}
}

// TestGeminiGenerateStructuredIncludesAudio verifies that a provider-neutral
// audio part reaches Gemini as inline_data, not as placeholder text.
func TestGeminiGenerateStructuredIncludesAudio(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"reply\":\"I understood the audio\"}"}]}}]}`))
	}))
	defer server.Close()

	provider, err := NewGemini(GeminiConfig{APIKey: "test-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewGemini() error = %v", err)
	}
	_, err = provider.GenerateStructured(context.Background(), Request{
		Prompt: "Understand this customer request",
		Audio:  []Audio{{MIME: "audio/ogg", Data: "YmFzZS02NA=="}},
		Schema: map[string]any{"type": "OBJECT"},
	})
	if err != nil {
		t.Fatalf("GenerateStructured audio error = %v", err)
	}
	contents, _ := captured["contents"].([]any)
	if len(contents) == 0 {
		t.Fatal("Gemini request missing contents")
	}
	user, _ := contents[0].(map[string]any)
	parts, _ := user["parts"].([]any)
	found := false
	for _, raw := range parts {
		part, _ := raw.(map[string]any)
		inline, _ := part["inline_data"].(map[string]any)
		if inline != nil && inline["mime_type"] == "audio/ogg" && inline["data"] == "YmFzZS02NA==" {
			found = true
		}
	}
	if !found {
		t.Fatalf("audio inline_data missing from Gemini request: %#v", captured)
	}
}

func TestGeminiGenerateStructuredReturnsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"message":"API key not valid"}}`))
	}))
	defer server.Close()

	provider, err := NewGemini(GeminiConfig{APIKey: "secret-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewGemini() error = %v", err)
	}
	_, err = provider.GenerateStructured(context.Background(), Request{
		Prompt: "shirt",
		Schema: map[string]any{"type": "OBJECT"},
	})
	if err == nil {
		t.Fatal("GenerateStructured() returned no error")
	}
	if !strings.Contains(err.Error(), "API key not valid") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Fatalf("error leaked the API key: %v", err)
	}
}

func TestNewGeminiRequiresKey(t *testing.T) {
	_, err := NewGemini(GeminiConfig{})
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}

func TestNewGeminiRejectsRemoteHTTP(t *testing.T) {
	_, err := NewGemini(GeminiConfig{APIKey: "key", BaseURL: "http://example.com"})
	if err == nil {
		t.Fatal("NewGemini() accepted a remote HTTP base URL")
	}
}
