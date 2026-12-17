package emailstudio

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/billing"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Sender is the platform mailer. It returns the provider message id so billing
// can key the charge on the same fact the provider accepted.
type Sender interface {
	SendWithID(ctx context.Context, message email.Message) (string, error)
}

type UsageRecorder interface {
	RecordUsage(ctx context.Context, in billing.UsageInput) (*billing.UsageEvent, error)
	Quote(ctx context.Context, in billing.UsageInput) (*billing.Quote, error)
	RecordEmailDelivery(ctx context.Context, businessID uuid.UUID, provider, providerMessageID string, occurredAt time.Time) error
}

type Config struct {
	Provider        string
	Live            bool
	DefaultFrom     string
	DefaultFromName string
	StoreBaseURL    string
}

type Service struct {
	repo      *Repository
	sender    Sender
	usage     UsageRecorder
	logger    *slog.Logger
	cfg       Config
	now       func() time.Time
	userEmail func(ctx context.Context, userID uuid.UUID) (string, error)

	// delivery is the persistence the send path needs; it is the repository in
	// production and a fake in tests.
	delivery DeliveryStore
	// directory manages provider senders and domains for the settings page. It
	// is nil when the mail provider has no management API (the demo sender).
	directory SenderDirectory
	// importDrafter writes email HTML from a description. It is nil (or wraps an
	// unavailable provider) when no AI credentials are configured.
	importDrafter *ImportDrafter
	// dns reads TXT records, used to check each domain claim's own challenge.
	dns DNSResolver
	// queue decouples sending from the workflow dispatcher.
	queue chan deliveryJob
	// inflight counts jobs a worker is processing right now, so Drain (and an
	// orderly shutdown) cannot return mid-send.
	inflight atomic.Int64
}

func NewService(repo *Repository, sender Sender, usage UsageRecorder, logger *slog.Logger, cfg Config) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	service := &Service{
		repo: repo, sender: sender, usage: usage, logger: logger, cfg: cfg,
		now:      func() time.Time { return time.Now().UTC() },
		delivery: repo,
		dns:      netDNS{},
		queue:    make(chan deliveryJob, deliveryQueueDepth),
	}
	return service
}

func (s *Service) SetUserEmailResolver(resolver func(ctx context.Context, userID uuid.UUID) (string, error)) {
	s.userEmail = resolver
}

// ─── DTOs ────────────────────────────────────────────────────────────────────

type TemplateDTO struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Description      string    `json:"description"`
	Category         string    `json:"category"`
	EmailType        string    `json:"email_type"`
	Status           string    `json:"status"`
	Blocks           []Block   `json:"blocks"`
	IsDefaultFor     string    `json:"is_default_for,omitempty"`
	PublishedVersion int       `json:"published_version"`
	LibraryKey       string    `json:"library_key,omitempty"`
	IsOwned          bool      `json:"is_owned"`
	UsedByCount      int64     `json:"used_by_count"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type CreateTemplateInput struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Category    string  `json:"category"`
	EmailType   string  `json:"email_type"`
	Blocks      []Block `json:"blocks"`
	LibraryKey  string  `json:"library_key"`
	HTML        string  `json:"html"`
}

type UpdateTemplateInput struct {
	Name        *string  `json:"name"`
	Description *string  `json:"description"`
	Category    *string  `json:"category"`
	EmailType   *string  `json:"email_type"`
	Blocks      *[]Block `json:"blocks"`
}

type SettingsDTO struct {
	FromName        string            `json:"from_name"`
	FromEmail       string            `json:"from_email"`
	ReplyTo         string            `json:"reply_to"`
	LogoURL         string            `json:"logo_url"`
	PrimaryColor    string            `json:"primary_color"`
	AccentColor     string            `json:"accent_color"`
	FontFamily      string            `json:"font_family"`
	FooterAddress   string            `json:"footer_address"`
	LowStockAlertEmail string         `json:"low_stock_alert_email"`
	SocialLinks     map[string]string `json:"social_links"`
	Provider        string            `json:"provider"`
	Live            bool              `json:"live"`
	DefaultFrom     string            `json:"default_from"`
	DefaultFromName string            `json:"default_from_name"`
}

// UpdateSettingsInput deliberately has no from address or sender name: the
// address a customer sees is chosen from verified senders, never typed here,
// so a merchant cannot put an arbitrary address in the From header.
type UpdateSettingsInput struct {
	ReplyTo       *string            `json:"reply_to"`
	LogoURL       *string            `json:"logo_url"`
	PrimaryColor  *string            `json:"primary_color"`
	AccentColor   *string            `json:"accent_color"`
	FontFamily    *string            `json:"font_family"`
	FooterAddress *string            `json:"footer_address"`
	LowStockAlertEmail *string       `json:"low_stock_alert_email"`
	SocialLinks   *map[string]string `json:"social_links"`
}

type AutomationDTO struct {
	EventKey          string     `json:"event_key"`
	Label             string     `json:"label"`
	Description       string     `json:"description"`
	EmailType         string     `json:"email_type"`
	Available         bool       `json:"available"`
	UnavailableReason string     `json:"unavailable_reason,omitempty"`
	Enabled           bool       `json:"enabled"`
	TemplateID        string     `json:"template_id,omitempty"`
	TemplateName      string     `json:"template_name,omitempty"`
	Subject           string     `json:"subject"`
	DelaySeconds      int        `json:"delay_seconds"`
	SentCount         int64      `json:"sent_count"`
	LastSentAt        *time.Time `json:"last_sent_at,omitempty"`
}

type UpdateAutomationInput struct {
	Enabled      *bool   `json:"enabled"`
	TemplateID   *string `json:"template_id"`
	Subject      *string `json:"subject"`
	DelaySeconds *int    `json:"delay_seconds"`
}

type SendDTO struct {
	ID                string     `json:"id"`
	Recipient         string     `json:"recipient"`
	Subject           string     `json:"subject"`
	Status            string     `json:"status"`
	EventKey          string     `json:"event_key"`
	TemplateID        string     `json:"template_id,omitempty"`
	TemplateVersion   int        `json:"template_version"`
	Provider          string     `json:"provider"`
	ProviderMessageID string     `json:"provider_message_id,omitempty"`
	Error             string     `json:"error,omitempty"`
	DryRun            bool       `json:"dry_run"`
	CreatedAt         time.Time  `json:"created_at"`
	AcceptedAt        *time.Time `json:"accepted_at,omitempty"`
	HTML              string     `json:"html,omitempty"`
}

type PreviewResult struct {
	HTML     string   `json:"html"`
	Text     string   `json:"text"`
	Subject  string   `json:"subject"`
	Used     []string `json:"variables_used"`
	Warnings []string `json:"warnings"`
}

type UsageDTO struct {
	Sent        int64              `json:"sent"`
	Accepted    int64              `json:"accepted"`
	Failed      int64              `json:"failed"`
	SpendMinor  int64              `json:"spend_minor"`
	Currency    string             `json:"currency"`
	PeriodStart string             `json:"period_start"`
	Purchases   []TemplatePurchase `json:"purchases"`
}

// ─── Templates ───────────────────────────────────────────────────────────────

func (s *Service) ListTemplates(ctx context.Context, businessID uuid.UUID, category, search string) ([]TemplateDTO, error) {
	rows, err := s.repo.ListTemplates(ctx, businessID, category, search)
	if err != nil {
		return nil, err
	}
	purchases, _ := s.repo.ListPurchases(ctx, businessID)
	owned := map[string]bool{}
	for _, purchase := range purchases {
		owned[purchase.LibraryKey] = true
	}
	out := make([]TemplateDTO, 0, len(rows))
	for index := range rows {
		dto, err := s.templateDTO(ctx, &rows[index], owned)
		if err != nil {
			return nil, err
		}
		out = append(out, dto)
	}
	return out, nil
}

func (s *Service) templateDTO(ctx context.Context, template *Template, owned map[string]bool) (TemplateDTO, error) {
	blocks, err := ParseBlocks(template.Blocks)
	if err != nil {
		return TemplateDTO{}, err
	}
	count, _, err := s.repo.CountAutomationsUsing(ctx, template.ID)
	if err != nil {
		return TemplateDTO{}, err
	}
	key := ""
	if template.LibraryKey != nil {
		key = *template.LibraryKey
	}
	published := 0
	if template.PublishedVersion != nil {
		published = *template.PublishedVersion
	}
	isDefault := ""
	if template.IsDefaultFor != nil {
		isDefault = *template.IsDefaultFor
	}
	return TemplateDTO{
		ID: template.ID.String(), Name: template.Name, Description: template.Description,
		Category: template.Category, EmailType: template.EmailType, Status: template.Status,
		Blocks: blocks, IsDefaultFor: isDefault, PublishedVersion: published,
		LibraryKey: key, IsOwned: key == "" || owned[key], UsedByCount: count,
		UpdatedAt: template.UpdatedAt,
	}, nil
}

func (s *Service) GetTemplate(ctx context.Context, businessID, templateID uuid.UUID) (*TemplateDTO, error) {
	template, err := s.repo.GetTemplate(ctx, businessID, templateID)
	if err != nil {
		return nil, err
	}
	dto, err := s.templateDTO(ctx, template, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

func (s *Service) CreateTemplate(ctx context.Context, businessID uuid.UUID, userID *uuid.UUID, in CreateTemplateInput) (*TemplateDTO, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Untitled email"
	}
	emailType := strings.TrimSpace(in.EmailType)
	if !isKnownEmailType(emailType) {
		emailType = "order_confirmation"
	}
	blocks := in.Blocks
	category := strings.TrimSpace(in.Category)
	description := strings.TrimSpace(in.Description)
	if key := strings.TrimSpace(in.LibraryKey); key != "" {
		entry, ok := LibraryTemplateByKey(key)
		if !ok {
			return nil, apperrors.Invalid(fmt.Errorf("unknown starter template"))
		}
		if entry.IsPremium {
			purchases, err := s.repo.ListPurchases(ctx, businessID)
			if err != nil {
				return nil, err
			}
			owned := false
			for _, purchase := range purchases {
				if purchase.LibraryKey == key {
					owned = true
					break
				}
			}
			if !owned {
				return nil, apperrors.Conflict(fmt.Errorf("purchase this template before using it"))
			}
		}
		blocks = entry.Blocks
		emailType = entry.EmailType
		if name == "Untitled email" {
			name = entry.Name
		}
		if description == "" {
			description = entry.Description
		}
		if category == "" {
			category = entry.Category
		}
	}
	if len(blocks) == 0 {
		blocks = DefaultBlocks(emailType)
	}
	if err := ValidateBlocks(blocks); err != nil {
		return nil, apperrors.Invalid(err)
	}
	raw, err := MarshalBlocks(blocks)
	if err != nil {
		return nil, err
	}
	if category == "" {
		category = "general"
	}
	template := &Template{
		BusinessID: businessID, Name: name, Description: description, Category: category,
		EmailType: emailType, Status: "draft", Blocks: models.JSONB(raw),
		SchemaVersion: BlockSchemaVersion, CreatedBy: userID,
	}
	if key := strings.TrimSpace(in.LibraryKey); key != "" {
		libraryKey := key
		template.LibraryKey = &libraryKey
	}
	if err := s.repo.CreateTemplate(ctx, template); err != nil {
		return nil, err
	}
	dto, err := s.templateDTO(ctx, template, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

func (s *Service) UpdateTemplate(ctx context.Context, businessID, templateID uuid.UUID, in UpdateTemplateInput) (*TemplateDTO, error) {
	template, err := s.repo.GetTemplate(ctx, businessID, templateID)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		if name := strings.TrimSpace(*in.Name); name != "" {
			template.Name = name
		}
	}
	if in.Description != nil {
		template.Description = strings.TrimSpace(*in.Description)
	}
	if in.Category != nil && strings.TrimSpace(*in.Category) != "" {
		template.Category = strings.TrimSpace(*in.Category)
	}
	if in.EmailType != nil && isKnownEmailType(*in.EmailType) {
		template.EmailType = *in.EmailType
	}
	if in.Blocks != nil {
		if err := ValidateBlocks(*in.Blocks); err != nil {
			return nil, apperrors.Invalid(err)
		}
		raw, err := MarshalBlocks(*in.Blocks)
		if err != nil {
			return nil, err
		}
		template.Blocks = models.JSONB(raw)
	}
	if err := s.repo.SaveTemplate(ctx, template); err != nil {
		return nil, err
	}
	dto, err := s.templateDTO(ctx, template, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

func (s *Service) DeleteTemplate(ctx context.Context, businessID, templateID uuid.UUID) error {
	count, events, err := s.repo.CountAutomationsUsing(ctx, templateID)
	if err != nil {
		return err
	}
	if count > 0 {
		return apperrors.Conflict(fmt.Errorf("this template is used by %s; change that automation first", strings.Join(events, ", ")))
	}
	return s.repo.DeleteTemplate(ctx, businessID, templateID)
}

func (s *Service) DuplicateTemplate(ctx context.Context, businessID, templateID uuid.UUID, userID *uuid.UUID) (*TemplateDTO, error) {
	template, err := s.repo.GetTemplate(ctx, businessID, templateID)
	if err != nil {
		return nil, err
	}
	copyRow := &Template{
		BusinessID: businessID, Name: template.Name + " copy", Description: template.Description,
		Category: template.Category, EmailType: template.EmailType, Status: "draft",
		Blocks: template.Blocks, SchemaVersion: template.SchemaVersion,
		ForkedFromID: &template.ID, CreatedBy: userID,
	}
	if err := s.repo.CreateTemplate(ctx, copyRow); err != nil {
		return nil, err
	}
	dto, err := s.templateDTO(ctx, copyRow, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

// Publish renders the template once with sample data and stores an immutable
// version. Sending always re-renders with the real event data.
func (s *Service) PublishTemplate(ctx context.Context, businessID, templateID uuid.UUID, userID *uuid.UUID) (*TemplateDTO, error) {
	template, err := s.repo.GetTemplate(ctx, businessID, templateID)
	if err != nil {
		return nil, err
	}
	blocks, err := ParseBlocks(template.Blocks)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("add at least one section before publishing this template"))
	}
	settings, err := s.repo.GetSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	s.applyDefaults(settings)
	sample := s.buildData(ctx, businessID, template.EmailType, nil, settings)
	result, err := RenderEmail(template.EmailType, blocks, sample, *settings)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("this template cannot be published: %w", err))
	}
	version, err := s.repo.NextVersion(ctx, templateID)
	if err != nil {
		return nil, err
	}
	variables := `[`
	for index, path := range result.Used {
		if index > 0 {
			variables += ","
		}
		variables += strconv.Quote(path)
	}
	variables += `]`
	row := &TemplateVersion{
		TemplateID: template.ID, BusinessID: businessID, Version: version,
		Blocks: template.Blocks, CompiledHTML: result.HTML,
		Variables: models.JSONB(variables), SchemaVersion: BlockSchemaVersion, CreatedBy: userID,
	}
	if err := s.repo.CreateVersion(ctx, row); err != nil {
		return nil, err
	}
	template.PublishedVersion = &version
	template.Status = "published"
	if err := s.repo.SaveTemplate(ctx, template); err != nil {
		return nil, err
	}
	dto, err := s.templateDTO(ctx, template, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

func (s *Service) SetDefaultTemplate(ctx context.Context, businessID, templateID uuid.UUID) (*TemplateDTO, error) {
	template, err := s.repo.GetTemplate(ctx, businessID, templateID)
	if err != nil {
		return nil, err
	}
	if template.PublishedVersion == nil {
		return nil, apperrors.Invalid(fmt.Errorf("publish this template before making it the default"))
	}
	if err := s.repo.ClearDefault(ctx, businessID, template.EmailType); err != nil {
		return nil, err
	}
	emailType := template.EmailType
	template.IsDefaultFor = &emailType
	if err := s.repo.SaveTemplate(ctx, template); err != nil {
		return nil, err
	}
	dto, err := s.templateDTO(ctx, template, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return &dto, nil
}

// ─── Rendering ───────────────────────────────────────────────────────────────

func (s *Service) Preview(ctx context.Context, businessID uuid.UUID, emailType string, blocks []Block) (*PreviewResult, error) {
	if !isKnownEmailType(emailType) {
		return nil, apperrors.Invalid(fmt.Errorf("unknown email type"))
	}
	settings, err := s.repo.GetSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	s.applyDefaults(settings)
	data := s.buildData(ctx, businessID, emailType, nil, settings)
	result, err := RenderEmail(emailType, blocks, data, *settings)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	return &PreviewResult{HTML: result.HTML, Text: result.Text, Subject: subjectFor(emailType), Used: result.Used, Warnings: result.Warnings}, nil
}

func (s *Service) PreviewTemplate(ctx context.Context, businessID, templateID uuid.UUID) (*PreviewResult, error) {
	template, err := s.repo.GetTemplate(ctx, businessID, templateID)
	if err != nil {
		return nil, err
	}
	blocks, err := ParseBlocks(template.Blocks)
	if err != nil {
		return nil, err
	}
	return s.Preview(ctx, businessID, template.EmailType, blocks)
}

func (s *Service) ValidateHTML(ctx context.Context, raw, emailType string) SanitizeResult {
	result := Sanitize(raw)
	if result.HTML == "" {
		return result
	}
	// Check the markup against the variables this email type can actually
	// render. An unknown type is permissive so nothing is accepted that could
	// not render later under a known type.
	allowed := allVariablePaths
	if isKnownEmailType(emailType) {
		allowed = variablePathsFor(emailType)
	}
	if _, _, _, err := compileVariables(result.HTML, allowed); err != nil {
		problems := []string{err.Error()}
		var variableError *VariableError
		if errors.As(err, &variableError) {
			problems = variableError.Problems
		}
		for _, message := range problems {
			result.Errors = append(result.Errors, Issue{Message: message})
		}
	}
	return result
}

func (s *Service) ImportHTML(ctx context.Context, businessID uuid.UUID, userID *uuid.UUID, in CreateTemplateInput) (*TemplateDTO, error) {
	// Normalise the type before validating: the template is saved with this
	// type, so it has to be the type its variables were checked against.
	if in.EmailType == "" {
		in.EmailType = "campaign"
	}
	if !isKnownEmailType(in.EmailType) {
		in.EmailType = "campaign"
	}
	result := s.ValidateHTML(ctx, in.HTML, in.EmailType)
	if len(result.Errors) > 0 {
		return nil, apperrors.Invalid(fmt.Errorf("%s", result.Errors[0].Message))
	}
	blocks := []Block{{
		ID: "imported", Type: "html", Props: map[string]any{"html": result.HTML},
	}}
	template, err := s.CreateTemplate(ctx, businessID, userID, CreateTemplateInput{
		Name: in.Name, Description: in.Description, Category: in.Category,
		EmailType: in.EmailType, Blocks: blocks,
	})
	if err != nil {
		return nil, err
	}
	row, err := s.repo.GetTemplate(ctx, businessID, uuid.MustParse(template.ID))
	if err != nil {
		return nil, err
	}
	row.SourceHTML = result.HTML
	if err := s.repo.SaveTemplate(ctx, row); err != nil {
		return nil, err
	}
	return template, nil
}

// ─── Library and purchases ───────────────────────────────────────────────────

func (s *Service) Library(ctx context.Context, businessID uuid.UUID) ([]LibraryTemplate, error) {
	purchases, err := s.repo.ListPurchases(ctx, businessID)
	if err != nil {
		return nil, err
	}
	owned := map[string]bool{}
	for _, purchase := range purchases {
		owned[purchase.LibraryKey] = true
	}
	out := Library()
	for index := range out {
		if out[index].Key == "" {
			continue
		}
		out[index].Blocks = nil
		out[index].Thumbnail = ""
		if !out[index].IsPremium || owned[out[index].Key] {
			out[index].PriceMinor = 0
		}
	}
	return out, nil
}

func (s *Service) PurchaseTemplate(ctx context.Context, businessID uuid.UUID, userID *uuid.UUID, key string) (*TemplateDTO, error) {
	entry, ok := LibraryTemplateByKey(key)
	if !ok {
		return nil, apperrors.NotFound(fmt.Errorf("template not found"))
	}
	purchases, err := s.repo.ListPurchases(ctx, businessID)
	if err != nil {
		return nil, err
	}
	for _, purchase := range purchases {
		if purchase.LibraryKey == key {
			return s.CreateTemplate(ctx, businessID, userID, CreateTemplateInput{LibraryKey: key})
		}
	}
	if entry.IsPremium && entry.PriceMinor > 0 {
		if s.usage == nil {
			return nil, apperrors.Unavailable(fmt.Errorf("billing is not configured"))
		}
		zero := int64(0)
		input := billing.UsageInput{
			BusinessID: businessID, ServiceKey: "email_template", Provider: "bizup",
			ProviderReference: key, Quantity: 1, Unit: "template",
			ProviderCostNanos: &zero, ProviderCurrency: "NGN",
			IdempotencyKey:    "email_template_" + key,
			RelatedEntityType: "email_template", RelatedEntityID: key,
			OccurredAt: s.now(),
		}
		event, err := s.usage.RecordUsage(ctx, input)
		if err != nil {
			var insufficient *billing.InsufficientBalanceError
			if errors.As(err, &insufficient) {
				return nil, apperrors.Conflict(fmt.Errorf("your wallet needs %s more to buy this template", formatMoney(insufficient.RequiredMinor-insufficient.AvailableMinor, "NGN")))
			}
			return nil, err
		}
		purchase := &TemplatePurchase{
			BusinessID: businessID, LibraryKey: key, PurchasedBy: userID,
			PriceMinor: entry.PriceMinor, Currency: entry.Currency,
		}
		if event != nil {
			purchase.UsageEventID = &event.ID
		}
		if err := s.repo.AddPurchase(ctx, purchase); err != nil {
			return nil, err
		}
	}
	return s.CreateTemplate(ctx, businessID, userID, CreateTemplateInput{LibraryKey: key})
}

// ─── Settings ────────────────────────────────────────────────────────────────

func (s *Service) Settings(ctx context.Context, businessID uuid.UUID) (*SettingsDTO, error) {
	settings, err := s.repo.GetSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	s.applyDefaults(settings)
	links := map[string]string{}
	if len(settings.SocialLinks) > 0 {
		_ = jsonUnmarshal(settings.SocialLinks, &links)
	}
	dto := &SettingsDTO{
		FromName: settings.FromName, FromEmail: settings.FromEmail, ReplyTo: settings.ReplyTo,
		LogoURL: settings.LogoURL, PrimaryColor: settings.PrimaryColor, AccentColor: settings.AccentColor,
		FontFamily: settings.FontFamily, FooterAddress: settings.FooterAddress, LowStockAlertEmail: settings.LowStockAlertEmail, SocialLinks: links,
		Provider: s.cfg.Provider, Live: s.cfg.Live && s.cfg.Provider == "brevo",
		DefaultFrom: s.cfg.DefaultFrom, DefaultFromName: s.cfg.DefaultFromName,
	}
	// Report the address that actually goes in the From header, so no screen
	// can show the platform default while a merchant sender is in use.
	if sender, senderErr := s.repo.DefaultSenderAddress(ctx, businessID); senderErr == nil && sender != nil {
		dto.FromName, dto.FromEmail = sender.Name, sender.Email
	}
	return dto, nil
}

func (s *Service) UpdateSettings(ctx context.Context, businessID uuid.UUID, in UpdateSettingsInput) (*SettingsDTO, error) {
	settings, err := s.repo.GetSettings(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if in.ReplyTo != nil {
		replyTo := strings.TrimSpace(*in.ReplyTo)
		if replyTo != "" && !strings.Contains(replyTo, "@") {
			return nil, apperrors.Invalid(fmt.Errorf("enter a valid reply-to address"))
		}
		settings.ReplyTo = replyTo
	}
	if in.LogoURL != nil {
		settings.LogoURL = strings.TrimSpace(*in.LogoURL)
	}
	if in.PrimaryColor != nil && strings.TrimSpace(*in.PrimaryColor) != "" {
		settings.PrimaryColor = strings.TrimSpace(*in.PrimaryColor)
	}
	if in.AccentColor != nil && strings.TrimSpace(*in.AccentColor) != "" {
		settings.AccentColor = strings.TrimSpace(*in.AccentColor)
	}
	if in.FontFamily != nil {
		settings.FontFamily = strings.TrimSpace(*in.FontFamily)
	}
	if in.FooterAddress != nil {
		settings.FooterAddress = strings.TrimSpace(*in.FooterAddress)
	}
	if in.LowStockAlertEmail != nil {
		alertEmail := strings.TrimSpace(*in.LowStockAlertEmail)
		if alertEmail != "" && !strings.Contains(alertEmail, "@") {
			return nil, apperrors.Invalid(fmt.Errorf("enter a valid low-stock alert address"))
		}
		settings.LowStockAlertEmail = alertEmail
	}
	if in.SocialLinks != nil {
		raw, err := jsonMarshal(*in.SocialLinks)
		if err != nil {
			return nil, err
		}
		settings.SocialLinks = models.JSONB(raw)
	}
	if err := s.repo.SaveSettings(ctx, settings); err != nil {
		return nil, err
	}
	return s.Settings(ctx, businessID)
}

// ─── Automations ─────────────────────────────────────────────────────────────

func (s *Service) Automations(ctx context.Context, businessID uuid.UUID) ([]AutomationDTO, error) {
	rows, err := s.repo.ListAutomations(ctx, businessID)
	if err != nil {
		return nil, err
	}
	byKey := map[string]Automation{}
	for _, row := range rows {
		byKey[row.EventKey] = row
	}
	type stat struct {
		EventKey string    `gorm:"column:event_key"`
		Count    int64     `gorm:"column:count"`
		Last     time.Time `gorm:"column:last"`
	}
	var stats []stat
	// Only sends the provider accepted count as sent: a failed render or a
	// rejected send is email history, not a delivery the merchant received.
	_ = s.repo.DB().WithContext(ctx).Table("email_sends").
		Select("event_key, COUNT(*) AS count, MAX(created_at) AS last").
		Where("business_id = ? AND dry_run = FALSE AND status = ?", businessID, "accepted").
		Group("event_key").Scan(&stats).Error
	statByKey := map[string]stat{}
	for _, entry := range stats {
		statByKey[entry.EventKey] = entry
	}
	templates, err := s.repo.ListTemplates(ctx, businessID, "", "")
	if err != nil {
		return nil, err
	}
	templateNames := map[string]string{}
	for _, template := range templates {
		templateNames[template.ID.String()] = template.Name
	}
	out := make([]AutomationDTO, 0, len(EventCatalog))
	for _, definition := range EventCatalog {
		row := byKey[definition.Key]
		dto := AutomationDTO{
			EventKey: definition.Key, Label: definition.Label, Description: definition.Description,
			EmailType: definition.EmailType, Available: definition.Available,
			UnavailableReason: definition.UnavailableReason,
			Enabled:           row.Enabled, Subject: row.Subject, DelaySeconds: row.DelaySeconds,
		}
		if row.TemplateID != nil {
			dto.TemplateID = row.TemplateID.String()
			dto.TemplateName = templateNames[row.TemplateID.String()]
		}
		if entry, ok := statByKey[definition.Key]; ok {
			dto.SentCount = entry.Count
			last := entry.Last
			dto.LastSentAt = &last
		}
		out = append(out, dto)
	}
	return out, nil
}

func (s *Service) UpdateAutomation(ctx context.Context, businessID uuid.UUID, eventKey string, in UpdateAutomationInput) (*AutomationDTO, error) {
	definition, ok := EventDefinitionByKey(eventKey)
	if !ok {
		return nil, apperrors.NotFound(fmt.Errorf("unknown email event"))
	}
	if !definition.Available {
		return nil, apperrors.Invalid(fmt.Errorf("%s", definition.UnavailableReason))
	}
	row, err := s.repo.GetAutomation(ctx, businessID, eventKey)
	if err != nil {
		if !isNotFound(err) {
			return nil, err
		}
		row = &Automation{BusinessID: businessID, EventKey: eventKey}
	}
	if in.TemplateID != nil {
		value := strings.TrimSpace(*in.TemplateID)
		if value == "" {
			row.TemplateID = nil
		} else {
			templateID, parseErr := uuid.Parse(value)
			if parseErr != nil {
				return nil, apperrors.Invalid(fmt.Errorf("invalid template"))
			}
			row.TemplateID = &templateID
		}
	}
	if in.Subject != nil {
		subject := strings.TrimSpace(*in.Subject)
		if len(subject) > 200 {
			return nil, apperrors.Invalid(fmt.Errorf("keep the subject under 200 characters"))
		}
		row.Subject = subject
	}
	if in.DelaySeconds != nil {
		if *in.DelaySeconds < 0 || *in.DelaySeconds > 604800 {
			return nil, apperrors.Invalid(fmt.Errorf("choose a delay between 0 and 7 days"))
		}
		row.DelaySeconds = *in.DelaySeconds
	}
	if in.Enabled != nil {
		row.Enabled = *in.Enabled
	}
	// Every automation needs a complete provision before it is saved: a
	// published template of the type this event renders, and a subject. A
	// partial automation would silently send nothing, or send the wrong
	// design, so it is rejected whether the toggle is on or off.
	if row.TemplateID == nil {
		return nil, apperrors.Invalid(fmt.Errorf("choose a published template for this email"))
	}
	template, err := s.repo.GetTemplate(ctx, businessID, *row.TemplateID)
	if err != nil {
		return nil, err
	}
	if template.PublishedVersion == nil {
		return nil, apperrors.Invalid(fmt.Errorf("publish %q before using it in an automation", template.Name))
	}
	if template.EmailType != definition.EmailType {
		return nil, apperrors.Invalid(fmt.Errorf("choose a %s template for this email; %q is a %s template",
			strings.ToLower(emailTypeLabel(definition.EmailType)), template.Name, strings.ToLower(emailTypeLabel(template.EmailType))))
	}
	if strings.TrimSpace(row.Subject) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("add a subject for this email"))
	}
	if err := s.repo.UpsertAutomation(ctx, row); err != nil {
		return nil, err
	}
	list, err := s.Automations(ctx, businessID)
	if err != nil {
		return nil, err
	}
	for _, dto := range list {
		if dto.EventKey == eventKey {
			return &dto, nil
		}
	}
	return nil, apperrors.NotFound(fmt.Errorf("automation not found"))
}

// ─── Activity and usage ──────────────────────────────────────────────────────

func (s *Service) Activity(ctx context.Context, businessID uuid.UUID, status, templateID, from, to string, limit, offset int) ([]SendDTO, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, total, err := s.repo.ListSends(ctx, businessID, status, templateID, from, to, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	out := make([]SendDTO, 0, len(rows))
	for _, row := range rows {
		dto := SendDTO{
			ID: row.ID.String(), Recipient: row.Recipient, Subject: row.Subject, Status: row.Status,
			EventKey: row.EventKey, TemplateVersion: row.TemplateVersion, Provider: row.Provider,
			ProviderMessageID: row.ProviderMessageID, Error: row.Error, DryRun: row.DryRun,
			CreatedAt: row.CreatedAt, AcceptedAt: row.AcceptedAt,
		}
		if row.TemplateID != nil {
			dto.TemplateID = row.TemplateID.String()
		}
		out = append(out, dto)
	}
	return out, total, nil
}

func (s *Service) ActivityDetail(ctx context.Context, businessID, sendID uuid.UUID) (*SendDTO, error) {
	row, err := s.repo.GetSend(ctx, businessID, sendID)
	if err != nil {
		return nil, err
	}
	dto := SendDTO{
		ID: row.ID.String(), Recipient: row.Recipient, Subject: row.Subject, Status: row.Status,
		EventKey: row.EventKey, TemplateVersion: row.TemplateVersion, Provider: row.Provider,
		ProviderMessageID: row.ProviderMessageID, Error: row.Error, DryRun: row.DryRun,
		CreatedAt: row.CreatedAt, AcceptedAt: row.AcceptedAt, HTML: row.HTML,
	}
	if row.TemplateID != nil {
		dto.TemplateID = row.TemplateID.String()
	}
	return &dto, nil
}

func (s *Service) Usage(ctx context.Context, businessID uuid.UUID) (*UsageDTO, error) {
	now := s.now()
	since := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	totals, err := s.repo.UsageTotals(ctx, businessID, since)
	if err != nil {
		return nil, err
	}
	purchases, err := s.repo.ListPurchases(ctx, businessID)
	if err != nil {
		return nil, err
	}
	return &UsageDTO{
		Sent: totals.Sent, Accepted: totals.Accepted, Failed: totals.Failed,
		SpendMinor: totals.SpendMinor, Currency: totals.Currency,
		PeriodStart: totals.PeriodStart, Purchases: purchases,
	}, nil
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func (s *Service) applyDefaults(settings *Settings) {
	if strings.TrimSpace(settings.FromEmail) == "" {
		settings.FromEmail = s.cfg.DefaultFrom
		settings.SenderVerified = true
	}
	if strings.TrimSpace(settings.FromName) == "" {
		settings.FromName = s.cfg.DefaultFromName
	}
	if strings.TrimSpace(settings.PrimaryColor) == "" {
		settings.PrimaryColor = "#0B7A3B"
	}
}

func isKnownEmailType(value string) bool {
	for _, candidate := range EmailTypes {
		if candidate == value {
			return true
		}
	}
	return false
}

func isNotFound(err error) bool {
	var appErr *apperrors.Error
	return errors.As(err, &appErr) && appErr.Kind == apperrors.KindNotFound
}

func emailTypeLabel(emailType string) string {
	switch emailType {
	case "order_confirmation":
		return "Order confirmation"
	case "payment_receipt":
		return "Payment receipt"
	case "order_shipped":
		return "Order shipped"
	case "order_delivered":
		return "Order delivered"
	case "order_cancelled":
		return "Order cancelled"
	case "welcome":
		return "Welcome"
	case "campaign":
		return "Campaign"
	case "low_stock":
		return "Low stock alert"
	}
	return "matching"
}

func subjectFor(emailType string) string {
	switch emailType {
	case "order_confirmation":
		return "Your order is confirmed"
	case "payment_receipt":
		return "Payment received"
	case "order_shipped":
		return "Your order is on its way"
	case "order_delivered":
		return "Your order has been delivered"
	case "order_cancelled":
		return "Your order was cancelled"
	case "welcome":
		return "Welcome"
	case "low_stock":
		return "Low stock alert"
	}
	return "A message from the store"
}

func formatMoney(minor int64, currency string) string {
	symbol := map[string]string{"NGN": "₦", "USD": "$", "GHS": "GH₵", "KES": "KSh", "ZAR": "R", "XOF": "CFA "}[currency]
	if symbol == "" {
		symbol = currency + " "
	}
	negative := minor < 0
	if negative {
		minor = -minor
	}
	whole := minor / 100
	cents := minor % 100
	digits := strconv.FormatInt(whole, 10)
	var grouped strings.Builder
	for index, digit := range digits {
		if index > 0 && (len(digits)-index)%3 == 0 {
			grouped.WriteString(",")
		}
		grouped.WriteRune(digit)
	}
	value := symbol + grouped.String()
	if cents != 0 {
		value += "." + strconv.Itoa(int(cents/10)) + strconv.Itoa(int(cents%10))
	}
	if negative {
		return "-" + value
	}
	return value
}
