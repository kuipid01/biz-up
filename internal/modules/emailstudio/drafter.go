package emailstudio

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// ImportDraft is one generated email.
type ImportDraft struct {
	Name string `json:"name"`
	HTML string `json:"html"`
}

// ImportDraftRequest is everything the model is allowed to know about a store
// and the design the merchant asked for.
type ImportDraftRequest struct {
	BusinessID uuid.UUID
	EmailType  string
	Prompt     string
	Images     []ai.Image
	Facts      StoreFacts
}

// AIUsageMeter records real provider usage against the merchant's billing
// account. It is optional so tests and deployments without billing still work.
type AIUsageMeter interface {
	RecordAIUsage(ctx context.Context, businessID uuid.UUID, response ai.Response, occurredAt time.Time) error
}

// ImportDrafter turns a description (and optionally a reference image) into
// importable HTML using any structured-output provider.
type ImportDrafter struct {
	provider ai.Provider
	meter    AIUsageMeter
	logger   *slog.Logger
}

// NewImportDrafter creates a drafter. A nil provider becomes unavailable, so
// the endpoint reports that AI is off instead of failing mid-request.
func NewImportDrafter(provider ai.Provider) *ImportDrafter {
	if provider == nil {
		provider = ai.Unavailable{}
	}
	return &ImportDrafter{provider: provider, logger: slog.Default()}
}

func (d *ImportDrafter) SetUsageMeter(meter AIUsageMeter) { d.meter = meter }

// Available reports whether a provider is configured.
func (d *ImportDrafter) Available() bool {
	_, unavailable := d.provider.(ai.Unavailable)
	return !unavailable
}

// Draft generates one email from the merchant brief.
func (d *ImportDrafter) Draft(ctx context.Context, req ImportDraftRequest) (ImportDraft, error) {
	return d.generate(ctx, req, "")
}

// Repair sends the rejected document back with the exact checks it failed, so a
// single retry can fix an invalid variable or a stripped attribute.
func (d *ImportDrafter) Repair(ctx context.Context, req ImportDraftRequest, previous string, problems []string) (ImportDraft, error) {
	var out strings.Builder
	out.WriteString("\n\nYour previous HTML failed these import checks:\n")
	for index, problem := range problems {
		if index == 8 {
			break
		}
		out.WriteString("- " + problem + "\n")
	}
	out.WriteString("\nReturn a corrected design that passes every rule. Keep the same intent and visual direction.\n")
	out.WriteString("\nPREVIOUS HTML\n")
	out.WriteString(previous)
	return d.generate(ctx, req, out.String())
}

func (d *ImportDrafter) generate(ctx context.Context, req ImportDraftRequest, extra string) (ImportDraft, error) {
	response, err := d.provider.GenerateStructured(ctx, ai.Request{
		BusinessID:        req.BusinessID,
		SystemInstruction: importSystemPrompt,
		Prompt:            ImportPrompt(req.EmailType, req.Facts, req.Prompt) + extra,
		Images:            req.Images,
		Schema:            importSchema(),
		Temperature:       0.4,
	})
	if err != nil {
		if err == ai.ErrNotConfigured {
			return ImportDraft{}, apperrors.Unavailable(err)
		}
		return ImportDraft{}, apperrors.Unavailable(fmt.Errorf("generate email HTML: %w", err))
	}
	if d.meter != nil && req.BusinessID != uuid.Nil {
		// Metering is best effort here: the provider has already been paid for
		// this response, so a missing rate card must not throw the document
		// away. Log loudly instead, because usage that cannot be billed is a
		// platform configuration gap an operator has to close.
		if err := d.meter.RecordAIUsage(ctx, req.BusinessID, response, time.Now().UTC()); err != nil {
			d.logger.Error("AI usage could not be billed", "business_id", req.BusinessID, "error", err)
		}
	}
	var payload ImportDraft
	if err := json.Unmarshal(response.JSON, &payload); err != nil {
		return ImportDraft{}, fmt.Errorf("decode generated email: %w", err)
	}
	payload.HTML = stripCodeFence(payload.HTML)
	if strings.TrimSpace(payload.HTML) == "" {
		return ImportDraft{}, fmt.Errorf("the AI response did not include HTML")
	}
	payload.Name = strings.TrimSpace(payload.Name)
	if runes := []rune(payload.Name); len(runes) > 120 {
		payload.Name = string(runes[:120])
	}
	return payload, nil
}

// stripCodeFence removes a Markdown fence if a model wrapped the document in
// one despite the schema.
func stripCodeFence(value string) string {
	trimmed := strings.TrimSpace(value)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	if newline := strings.IndexByte(trimmed, '\n'); newline >= 0 {
		trimmed = trimmed[newline+1:]
	}
	trimmed = strings.TrimSuffix(strings.TrimSpace(trimmed), "```")
	return strings.TrimSpace(trimmed)
}
