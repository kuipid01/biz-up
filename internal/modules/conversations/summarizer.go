package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/platform/ai"
)

// GeminiConversationSummarizer is a ConversationSummarizer backed by an
// ai.Provider (Gemini or OpenAI-compatible). It produces an updated rolling
// summary from the previous summary plus newly added messages.
type GeminiConversationSummarizer struct {
	provider ai.Provider
}

// NewGeminiConversationSummarizer wraps an ai.Provider.
func NewGeminiConversationSummarizer(provider ai.Provider) *GeminiConversationSummarizer {
	return &GeminiConversationSummarizer{provider: provider}
}

func (s *GeminiConversationSummarizer) Summarize(ctx context.Context, previous assistant.ConversationSummary, newMessages []ConversationMessage) (assistant.ConversationSummary, error) {
	if s == nil || s.provider == nil {
		return previous, fmt.Errorf("summarizer provider not configured")
	}
	var b strings.Builder
	b.WriteString("PREVIOUS SUMMARY (JSON):\n")
	raw, _ := json.Marshal(previous)
	b.WriteString(string(raw))
	b.WriteString("\n\nNEW MESSAGES:\n")
	for _, m := range newMessages {
		text := strings.TrimSpace(m.Text)
		if text == "" {
			text = "[attachment]"
		}
		fmt.Fprintf(&b, "- [%s] %s\n", m.SenderRole, text)
	}
	b.WriteString("\nUpdate the summary. Keep it compact. Do not store cart quantities or payment status. Return JSON only.")
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"preferences":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"open_requests":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"commitments":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"complaints":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"conversation_notes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
	}
	resp, err := s.provider.GenerateStructured(ctx, ai.Request{
		SystemInstruction: "You summarize WhatsApp shopping conversations into compact JSON. Database state is authoritative; only store conversational details not in structured records.",
		Prompt:            b.String(),
		Schema:            schema,
		Temperature:       0.2,
	})
	if err != nil {
		return previous, err
	}
	var updated assistant.ConversationSummary
	if err := json.Unmarshal(resp.JSON, &updated); err != nil {
		return previous, err
	}
	return updated, nil
}