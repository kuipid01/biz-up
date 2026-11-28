package emailstudio

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	maxImportPromptRunes = 1500
	maxImportImageBytes  = 3 << 20
)

var importImageMIME = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true,
}

// ImportBriefDTO carries the copy-paste prompt and whether this server can
// generate an email itself.
type ImportBriefDTO struct {
	Available bool   `json:"available"`
	Prompt    string `json:"prompt"`
	EmailType string `json:"email_type"`
}

type GenerateImageInput struct {
	MIME string `json:"mime"`
	Data string `json:"data"`
}

type GenerateHTMLInput struct {
	Prompt    string              `json:"prompt"`
	EmailType string              `json:"email_type"`
	Image     *GenerateImageInput `json:"image,omitempty"`
}

// GenerateHTMLResult is the generated document plus the same validation the
// import box shows, so the merchant can save it immediately or fix it.
type GenerateHTMLResult struct {
	Name       string         `json:"name"`
	HTML       string         `json:"html"`
	Validation SanitizeResult `json:"validation"`
	Repaired   bool           `json:"repaired"`
}

// SetImportDrafter wires AI generation. Leaving it unset keeps the feature off
// without affecting the rest of Email Studio.
func (s *Service) SetImportDrafter(drafter *ImportDrafter) { s.importDrafter = drafter }

// AIImportAvailable reports whether this deployment can generate email HTML.
func (s *Service) AIImportAvailable() bool {
	return s.importDrafter != nil && s.importDrafter.Available()
}

// ImportBrief returns the prompt a merchant can take to any AI assistant. It is
// built from the same rules the platform AI receives.
func (s *Service) ImportBrief(ctx context.Context, businessID uuid.UUID, emailType string) (*ImportBriefDTO, error) {
	emailType = strings.TrimSpace(emailType)
	if emailType == "" {
		emailType = "campaign"
	}
	if !isKnownEmailType(emailType) {
		return nil, apperrors.Invalid(fmt.Errorf("unknown email type"))
	}
	settings, err := s.repo.GetSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	s.applyDefaults(settings)
	return &ImportBriefDTO{
		Available: s.AIImportAvailable(),
		Prompt:    ImportPrompt(emailType, s.storeFacts(ctx, businessID, settings), ""),
		EmailType: emailType,
	}, nil
}

// GenerateHTML asks the configured provider for an email and validates the
// result against the same import rules. One repair pass is attempted when the
// first document is rejected.
func (s *Service) GenerateHTML(ctx context.Context, businessID uuid.UUID, in GenerateHTMLInput) (*GenerateHTMLResult, error) {
	if !s.AIImportAvailable() {
		return nil, apperrors.Unavailable(fmt.Errorf("AI email generation is not configured on this server; set OPENAI_API_KEY or GEMINI_API_KEY"))
	}
	request := strings.TrimSpace(in.Prompt)
	switch {
	case request == "":
		return nil, apperrors.Invalid(fmt.Errorf("describe the email you want to generate"))
	case len([]rune(request)) > maxImportPromptRunes:
		return nil, apperrors.Invalid(fmt.Errorf("the description must be %d characters or fewer", maxImportPromptRunes))
	}
	emailType := strings.TrimSpace(in.EmailType)
	if emailType == "" {
		emailType = "campaign"
	}
	if !isKnownEmailType(emailType) {
		return nil, apperrors.Invalid(fmt.Errorf("unknown email type"))
	}
	images, err := importImages(in.Image)
	if err != nil {
		return nil, err
	}
	// One document plus at most one repair; a stuck provider must not hold the
	// request open past this.
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	settings, err := s.repo.GetSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	s.applyDefaults(settings)
	draftRequest := ImportDraftRequest{
		BusinessID: businessID,
		EmailType:  emailType,
		Prompt:     request,
		Images:     images,
		Facts:      s.storeFacts(ctx, businessID, settings),
	}
	draft, err := s.importDrafter.Draft(ctx, draftRequest)
	if err != nil {
		return nil, err
	}
	validation := s.ValidateHTML(ctx, draft.HTML, emailType)
	repaired := false
	if len(validation.Errors) > 0 {
		repairedDraft, repairErr := s.importDrafter.Repair(ctx, draftRequest, draft.HTML, issueMessages(validation.Errors))
		if repairErr != nil {
			s.logger.Warn("AI email repair failed", "error", repairErr)
		} else {
			repairedValidation := s.ValidateHTML(ctx, repairedDraft.HTML, emailType)
			if len(repairedValidation.Errors) < len(validation.Errors) {
				draft, validation, repaired = repairedDraft, repairedValidation, true
			}
		}
	}
	name := strings.TrimSpace(draft.Name)
	if name == "" {
		name = "AI " + importTypeLabel(emailType)
	}
	return &GenerateHTMLResult{
		Name: name, HTML: validation.HTML, Validation: validation, Repaired: repaired,
	}, nil
}

// storeFacts collects the branding a generated email may use.
func (s *Service) storeFacts(ctx context.Context, businessID uuid.UUID, settings *Settings) StoreFacts {
	facts := StoreFacts{
		LogoURL:      settings.LogoURL,
		PrimaryColor: settings.PrimaryColor,
		AccentColor:  settings.AccentColor,
		FontFamily:   settings.FontFamily,
		Address:      settings.FooterAddress,
		SupportEmail: settings.ReplyTo,
		Website:      strings.TrimRight(s.cfg.StoreBaseURL, "/"),
	}
	if name, err := s.delivery.BusinessName(ctx, businessID); err == nil {
		facts.Name = strings.TrimSpace(name)
	}
	return facts
}

func issueMessages(issues []Issue) []string {
	messages := make([]string, 0, len(issues))
	for _, issue := range issues {
		messages = append(messages, issue.Message)
	}
	return messages
}

// importImages validates and normalises one reference image.
func importImages(in *GenerateImageInput) ([]ai.Image, error) {
	if in == nil {
		return nil, nil
	}
	mime := strings.ToLower(strings.TrimSpace(in.MIME))
	data := strings.TrimSpace(in.Data)
	if strings.HasPrefix(strings.ToLower(data), "data:") {
		if comma := strings.Index(data, ","); comma >= 0 {
			meta := data[:comma]
			data = data[comma+1:]
			if mime == "" {
				if semicolon := strings.Index(meta, ";"); semicolon > len("data:") {
					mime = strings.ToLower(meta[len("data:"):semicolon])
				}
			}
		}
	}
	if !importImageMIME[mime] {
		return nil, apperrors.Invalid(fmt.Errorf("the reference image must be a PNG, JPEG or WebP"))
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("the reference image could not be read"))
	}
	if len(decoded) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("the reference image is empty"))
	}
	if len(decoded) > maxImportImageBytes {
		return nil, apperrors.Invalid(fmt.Errorf("the reference image must be %d MB or smaller", maxImportImageBytes>>20))
	}
	return []ai.Image{{MIME: mime, Data: base64.StdEncoding.EncodeToString(decoded)}}, nil
}
