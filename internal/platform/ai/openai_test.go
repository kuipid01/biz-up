package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

const openAIStubResponse = `{"id":"chatcmpl-1","model":"gpt-test","choices":[{"message":{"content":"{\"name\":\"Confirmation\",\"html\":\"<html></html>\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":6}}`

func TestOpenAISendsImagesAndLowercaseSchema(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(openAIStubResponse))
	}))
	defer server.Close()

	provider, err := NewOpenAI(OpenAIConfig{APIKey: "test-key", Model: "gpt-test", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewOpenAI() error = %v", err)
	}
	response, err := provider.GenerateStructured(context.Background(), Request{
		SystemInstruction: "Return JSON",
		Prompt:            "Design this email",
		Images:            []Image{{MIME: "image/png", Data: "abc123"}},
		Schema:            map[string]any{"type": "OBJECT", "properties": map[string]any{"name": map[string]any{"type": "STRING"}}},
	})
	if err != nil {
		t.Fatalf("GenerateStructured() error = %v", err)
	}
	if string(response.JSON) != `{"name":"Confirmation","html":"<html></html>"}` {
		t.Fatalf("JSON = %s", response.JSON)
	}

	messages, ok := captured["messages"].([]any)
	if !ok || len(messages) != 2 {
		t.Fatalf("messages = %v", captured["messages"])
	}
	user, ok := messages[1].(map[string]any)
	if !ok {
		t.Fatalf("user message = %v", messages[1])
	}
	parts, ok := user["content"].([]any)
	if !ok {
		t.Fatalf("content should be a part list when images are attached, got %T", user["content"])
	}
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want text + image", len(parts))
	}
	text, _ := parts[0].(map[string]any)
	if text["type"] != "text" || text["text"] != "Design this email" {
		t.Fatalf("text part = %v", parts[0])
	}
	image, _ := parts[1].(map[string]any)
	imageURL, _ := image["image_url"].(map[string]any)
	if image["type"] != "image_url" || imageURL["url"] != "data:image/png;base64,abc123" {
		t.Fatalf("image part = %v", parts[1])
	}

	format, _ := captured["response_format"].(map[string]any)
	schema, _ := format["json_schema"].(map[string]any)
	body, _ := schema["schema"].(map[string]any)
	properties, _ := body["properties"].(map[string]any)
	name, _ := properties["name"].(map[string]any)
	if body["type"] != "object" || name["type"] != "string" {
		t.Fatalf("schema types were not lowercased for OpenAI: %v", body)
	}
}

func TestOpenAIKeepsStringContentWithoutImages(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(openAIStubResponse))
	}))
	defer server.Close()

	provider, err := NewOpenAI(OpenAIConfig{APIKey: "test-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewOpenAI() error = %v", err)
	}
	if _, err := provider.GenerateStructured(context.Background(), Request{
		Prompt: "Design this email",
		Schema: map[string]any{"type": "OBJECT"},
	}); err != nil {
		t.Fatalf("GenerateStructured() error = %v", err)
	}

	messages, _ := captured["messages"].([]any)
	user, _ := messages[0].(map[string]any)
	if _, isString := user["content"].(string); !isString {
		t.Fatalf("content changed shape without images: %T", user["content"])
	}
}
