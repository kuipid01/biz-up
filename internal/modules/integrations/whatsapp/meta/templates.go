package meta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// TemplateInfo is one message template that already exists on a WhatsApp
// Business Account.
type TemplateInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Category string `json:"category"`
	Language string `json:"language"`
}

// CreateTemplateRequest is the body for POST /<WABA_ID>/message_templates.
type CreateTemplateRequest struct {
	Name            string              `json:"name"`
	Category        string              `json:"category"`
	Language        string              `json:"language"`
	ParameterFormat string              `json:"parameter_format,omitempty"`
	Components      []TemplateComponent `json:"components"`
}

// TemplateComponent is one part of a template, for example the BODY.
type TemplateComponent struct {
	Type    string           `json:"type"`
	Text    string           `json:"text,omitempty"`
	Example *TemplateExample `json:"example,omitempty"`
}

// TemplateExample gives Meta sample values for every {{n}} slot.
type TemplateExample struct {
	BodyText [][]string `json:"body_text,omitempty"`
}

// WABATemplates lists the templates on a WhatsApp Business Account.
// It is the existence check before a create, so a re-signup never makes
// a duplicate of a template the store already has.
func (c *Client) WABATemplates(ctx context.Context, wabaID, accessToken string) ([]TemplateInfo, error) {
	if strings.TrimSpace(wabaID) == "" {
		return nil, fmt.Errorf("waba_id is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return nil, fmt.Errorf("access token is required")
	}
	query := url.Values{}
	query.Set("fields", "id,name,status,category,language")
	query.Set("limit", "100")
	endpoint := c.apiURL("/" + strings.TrimSpace(wabaID) + "/message_templates?" + query.Encode())
	body, err := c.do(ctx, http.MethodGet, endpoint, accessToken, nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data []TemplateInfo `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode waba templates: %w", err)
	}
	return payload.Data, nil
}

// CreateTemplate creates one template on a WhatsApp Business Account.
// Meta puts it in PENDING status and reviews it. It can send only after
// Meta approves it.
func (c *Client) CreateTemplate(ctx context.Context, wabaID, accessToken string, req CreateTemplateRequest) (string, error) {
	if strings.TrimSpace(wabaID) == "" {
		return "", fmt.Errorf("waba_id is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return "", fmt.Errorf("access token is required")
	}
	if strings.TrimSpace(req.Name) == "" {
		return "", fmt.Errorf("template name is required")
	}
	if strings.TrimSpace(req.Category) == "" {
		req.Category = "UTILITY"
	}
	if strings.TrimSpace(req.Language) == "" {
		req.Language = "en_US"
	}
	endpoint := c.apiURL("/" + strings.TrimSpace(wabaID) + "/message_templates")
	body, err := c.do(ctx, http.MethodPost, endpoint, accessToken, req)
	if err != nil {
		return "", err
	}
	var payload struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Category string `json:"category"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("decode create template response: %w", err)
	}
	return payload.ID, nil
}

// IsTemplateAlreadyExists reports whether Meta refused a create because a
// template with this name and language already exists. That is a success
// for the auto-create job, not a failure.
func IsTemplateAlreadyExists(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		text := strings.ToLower(apiErr.Message + " " + apiErr.Details)
		return strings.Contains(text, "already exists") || strings.Contains(text, "duplicate")
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "already exists") || strings.Contains(text, "duplicate")
}
