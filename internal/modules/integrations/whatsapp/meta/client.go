// Package meta implements the WhatsApp Cloud API (Meta Graph API) calls BizUp
// needs: sending messages, reading a business phone number, and downloading
// inbound media.
package meta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultGraphBaseURL is Meta's Graph API host.
	DefaultGraphBaseURL = "https://graph.facebook.com"
	// DefaultGraphVersion is the pinned Graph version. Meta supports a version
	// for roughly two years, so this is bumped deliberately rather than
	// following "latest".
	DefaultGraphVersion = "v21.0"
)

// Client talks to the WhatsApp Cloud API.
type Client struct {
	baseURL    string
	version    string
	httpClient *http.Client
}

// NewClient builds a client against the public Graph API.
func NewClient(httpClient *http.Client) *Client {
	return NewClientWithBaseURL(DefaultGraphBaseURL, DefaultGraphVersion, httpClient)
}

// NewClientWithBaseURL allows tests to point the client at a local server.
func NewClientWithBaseURL(baseURL, version string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultGraphBaseURL
	}
	version = strings.Trim(strings.TrimSpace(version), "/")
	if version == "" {
		version = DefaultGraphVersion
	}
	return &Client{baseURL: baseURL, version: version, httpClient: httpClient}
}

// SetVersion changes the Graph API version used for subsequent calls.
func (c *Client) SetVersion(version string) {
	if v := strings.Trim(strings.TrimSpace(version), "/"); v != "" {
		c.version = v
	}
}

// APIError is a structured error returned by the Graph API.
type APIError struct {
	Status    int
	Code      int
	Type      string
	Message   string
	Details   string
	FBTraceID string
}

func (e *APIError) Error() string {
	message := strings.TrimSpace(e.Message)
	if message == "" {
		message = http.StatusText(e.Status)
	}
	if e.Details != "" {
		message = message + ": " + e.Details
	}
	if e.Code != 0 {
		return fmt.Sprintf("meta API error (status %d, code %d, type %s): %s", e.Status, e.Code, e.Type, message)
	}
	return fmt.Sprintf("meta API error (status %d): %s", e.Status, message)
}

// PhoneNumberDetails describes a WhatsApp business phone number.
type PhoneNumberDetails struct {
	ID                 string `json:"id"`
	DisplayPhoneNumber string `json:"display_phone_number"`
	VerifiedName       string `json:"verified_name"`
	QualityRating      string `json:"quality_rating"`
}

// PhoneNumber fetches the display number and verified name for a phone number ID.
// It doubles as a credential check: a bad token or unknown ID returns an error.
func (c *Client) PhoneNumber(ctx context.Context, phoneNumberID, accessToken string) (*PhoneNumberDetails, error) {
	if strings.TrimSpace(phoneNumberID) == "" {
		return nil, fmt.Errorf("phone_number_id is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return nil, fmt.Errorf("access token is required")
	}

	endpoint := c.apiURL("/" + strings.TrimSpace(phoneNumberID) + "?fields=display_phone_number,verified_name,quality_rating")
	body, err := c.do(ctx, http.MethodGet, endpoint, accessToken, nil)
	if err != nil {
		return nil, err
	}

	var details PhoneNumberDetails
	if err := json.Unmarshal(body, &details); err != nil {
		return nil, fmt.Errorf("decode phone number details: %w", err)
	}
	return &details, nil
}

// SendText sends a free-form text message. Meta only allows free-form messages
// inside the 24 hour customer service window; outside it a template is required.
func (c *Client) SendText(ctx context.Context, phoneNumberID, accessToken, to, text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("message text is required")
	}
	return c.send(ctx, phoneNumberID, accessToken, sendRequest{
		RecipientType: "individual",
		To:            NormalizeRecipient(to),
		Type:          "text",
		Text:          &textObject{PreviewURL: false, Body: text},
	})
}

// SendTemplate sends an approved template message, optionally filling body
// parameters in order ({{1}}, {{2}}, ...).
func (c *Client) SendTemplate(ctx context.Context, phoneNumberID, accessToken, to, templateName, language string, params []string) (string, error) {
	if strings.TrimSpace(templateName) == "" {
		return "", fmt.Errorf("template name is required")
	}
	if strings.TrimSpace(language) == "" {
		language = "en_US"
	}

	template := &templateObject{
		Name:     strings.TrimSpace(templateName),
		Language: templateLanguage{Code: strings.TrimSpace(language)},
	}
	if len(params) > 0 {
		parameters := make([]templateParameter, 0, len(params))
		for _, param := range params {
			parameters = append(parameters, templateParameter{Type: "text", Text: param})
		}
		template.Components = []templateComponent{{
			Type:       "body",
			Parameters: parameters,
		}}
	}

	return c.send(ctx, phoneNumberID, accessToken, sendRequest{
		RecipientType: "individual",
		To:            NormalizeRecipient(to),
		Type:          "template",
		Template:      template,
	})
}

// SendMedia sends an image, video, audio or document by public link.
func (c *Client) SendMedia(ctx context.Context, phoneNumberID, accessToken, to, mediaType, mediaURL, caption string) (string, error) {
	if strings.TrimSpace(mediaURL) == "" {
		return "", fmt.Errorf("media url is required")
	}

	kind := strings.ToLower(strings.TrimSpace(mediaType))
	if kind == "" {
		kind = "image"
	}

	media := &mediaObject{Link: mediaURL}
	if caption != "" && kind != "audio" {
		media.Caption = caption
	}

	request := sendRequest{
		RecipientType: "individual",
		To:            NormalizeRecipient(to),
		Type:          kind,
	}
	switch kind {
	case "image":
		request.Image = media
	case "video":
		request.Video = media
	case "audio":
		request.Audio = media
	case "document":
		request.Document = media
	default:
		return "", fmt.Errorf("unsupported media type %q", mediaType)
	}

	return c.send(ctx, phoneNumberID, accessToken, request)
}

// MarkRead marks an inbound message as read (blue ticks) for the customer.
func (c *Client) MarkRead(ctx context.Context, phoneNumberID, accessToken, messageID string) error {
	if strings.TrimSpace(messageID) == "" {
		return fmt.Errorf("message id is required")
	}
	payload := map[string]any{
		"messaging_product": "whatsapp",
		"status":            "read",
		"message_id":        strings.TrimSpace(messageID),
	}
	endpoint := c.apiURL("/" + strings.TrimSpace(phoneNumberID) + "/messages")
	_, err := c.do(ctx, http.MethodPost, endpoint, accessToken, payload)
	return err
}

// MediaInfo resolves a media ID to a temporary download URL.
func (c *Client) MediaInfo(ctx context.Context, mediaID, accessToken string) (*MediaInfo, error) {
	if strings.TrimSpace(mediaID) == "" {
		return nil, fmt.Errorf("media id is required")
	}
	endpoint := c.apiURL("/" + strings.TrimSpace(mediaID) + "?fields=id,url,mime_type,file_size")
	body, err := c.do(ctx, http.MethodGet, endpoint, accessToken, nil)
	if err != nil {
		return nil, err
	}

	var info MediaInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("decode media info: %w", err)
	}
	return &info, nil
}

// MediaInfo is the metadata Meta returns for an inbound media object.
type MediaInfo struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	MimeType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}

// DownloadMedia fetches the bytes behind a temporary media URL. The URL is
// short lived and requires the same access token.
func (c *Client) DownloadMedia(ctx context.Context, mediaURL, accessToken string) ([]byte, string, error) {
	if strings.TrimSpace(mediaURL) == "" {
		return nil, "", fmt.Errorf("media url is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return nil, "", fmt.Errorf("access token is required")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("create media request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("download media: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("read media body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("download media failed (status %d)", resp.StatusCode)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// TokenResponse is the business token returned when an Embedded Signup code is
// exchanged for access to a customer's WhatsApp Business Account.
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

// ExchangeCode trades the one-time Embedded Signup code for a business token.
// This must be a server-to-server call: the app secret never reaches the browser.
func (c *Client) ExchangeCode(ctx context.Context, appID, appSecret, code string) (*TokenResponse, error) {
	if strings.TrimSpace(appID) == "" {
		return nil, fmt.Errorf("meta app id is required")
	}
	if strings.TrimSpace(appSecret) == "" {
		return nil, fmt.Errorf("meta app secret is required")
	}
	if strings.TrimSpace(code) == "" {
		return nil, fmt.Errorf("embedded signup code is required")
	}

	query := url.Values{}
	query.Set("client_id", strings.TrimSpace(appID))
	query.Set("client_secret", strings.TrimSpace(appSecret))
	query.Set("code", strings.TrimSpace(code))
	endpoint := c.baseURL + "/" + c.version + "/oauth/access_token?" + query.Encode()

	body, err := c.do(ctx, http.MethodGet, endpoint, "", nil)
	if err != nil {
		return nil, err
	}

	return decodeTokenResponse(body)
}

// RefreshToken extends an expiring business token. Meta documents
// fb_exchange_token for expiring tokens; set_token_expires_in_60_days requests a
// new 60-day window and is dropped if Meta rejects it, so tokens that never
// expire still refresh without the flag.
func (c *Client) RefreshToken(ctx context.Context, appID, appSecret, accessToken string) (*TokenResponse, error) {
	if strings.TrimSpace(appID) == "" || strings.TrimSpace(appSecret) == "" {
		return nil, fmt.Errorf("meta app credentials are required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return nil, fmt.Errorf("access token is required")
	}

	query := url.Values{}
	query.Set("grant_type", "fb_exchange_token")
	query.Set("client_id", strings.TrimSpace(appID))
	query.Set("client_secret", strings.TrimSpace(appSecret))
	query.Set("fb_exchange_token", strings.TrimSpace(accessToken))
	query.Set("set_token_expires_in_60_days", "true")

	endpoint := c.baseURL + "/" + c.version + "/oauth/access_token?" + query.Encode()
	body, err := c.do(ctx, http.MethodGet, endpoint, "", nil)
	if err != nil {
		query.Del("set_token_expires_in_60_days")
		endpoint = c.baseURL + "/" + c.version + "/oauth/access_token?" + query.Encode()
		body, err = c.do(ctx, http.MethodGet, endpoint, "", nil)
		if err != nil {
			return nil, err
		}
	}

	return decodeTokenResponse(body)
}

func decodeTokenResponse(body []byte) (*TokenResponse, error) {
	var token TokenResponse
	if err := json.Unmarshal(body, &token); err != nil {
		return nil, fmt.Errorf("decode access token response: %w", err)
	}
	if strings.TrimSpace(token.AccessToken) == "" {
		return nil, fmt.Errorf("meta returned an empty access token")
	}
	return &token, nil
}

// IsTokenError reports whether Meta rejected a request because the token is
// expired, revoked or otherwise invalid.
func IsTokenError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Code {
	case 102, 190, 463, 467:
		return true
	}
	return apiErr.Type == "OAuthException"
}

// SubscribeApp subscribes BizUp's app to a customer's WhatsApp Business Account
// so Meta delivers that account's message webhooks to our callback.
func (c *Client) SubscribeApp(ctx context.Context, wabaID, accessToken string) error {
	if strings.TrimSpace(wabaID) == "" {
		return fmt.Errorf("waba_id is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return fmt.Errorf("access token is required")
	}
	endpoint := c.apiURL("/" + strings.TrimSpace(wabaID) + "/subscribed_apps")
	_, err := c.do(ctx, http.MethodPost, endpoint, accessToken, map[string]any{})
	return err
}

// RegisterPhoneNumber registers a business phone number for Cloud API use and
// sets its six-digit two-step verification PIN. Coexistence numbers are already
// registered, so callers skip this for them.
func (c *Client) RegisterPhoneNumber(ctx context.Context, phoneNumberID, accessToken, pin string) error {
	if strings.TrimSpace(phoneNumberID) == "" {
		return fmt.Errorf("phone_number_id is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return fmt.Errorf("access token is required")
	}
	pin = strings.TrimSpace(pin)
	if len(pin) != 6 {
		return fmt.Errorf("pin must be exactly 6 digits")
	}
	for _, digit := range pin {
		if digit < '0' || digit > '9' {
			return fmt.Errorf("pin must contain digits only")
		}
	}

	payload := map[string]any{
		"messaging_product": "whatsapp",
		"pin":               pin,
	}
	endpoint := c.apiURL("/" + strings.TrimSpace(phoneNumberID) + "/register")
	_, err := c.do(ctx, http.MethodPost, endpoint, accessToken, payload)
	return err
}

type sendRequest struct {
	MessagingProduct string          `json:"messaging_product"`
	RecipientType    string          `json:"recipient_type,omitempty"`
	To               string          `json:"to,omitempty"`
	Type             string          `json:"type,omitempty"`
	Text             *textObject     `json:"text,omitempty"`
	Template         *templateObject `json:"template,omitempty"`
	Image            *mediaObject    `json:"image,omitempty"`
	Video            *mediaObject    `json:"video,omitempty"`
	Audio            *mediaObject    `json:"audio,omitempty"`
	Document         *mediaObject    `json:"document,omitempty"`
}

type textObject struct {
	PreviewURL bool   `json:"preview_url"`
	Body       string `json:"body"`
}

type templateObject struct {
	Name       string              `json:"name"`
	Language   templateLanguage    `json:"language"`
	Components []templateComponent `json:"components,omitempty"`
}

type templateLanguage struct {
	Code string `json:"code"`
}

type templateComponent struct {
	Type       string              `json:"type"`
	Parameters []templateParameter `json:"parameters"`
}

type templateParameter struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mediaObject struct {
	Link    string `json:"link"`
	Caption string `json:"caption,omitempty"`
}

func (c *Client) send(ctx context.Context, phoneNumberID, accessToken string, body sendRequest) (string, error) {
	if strings.TrimSpace(phoneNumberID) == "" {
		return "", fmt.Errorf("phone_number_id is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return "", fmt.Errorf("access token is required")
	}
	if strings.TrimSpace(body.To) == "" {
		return "", fmt.Errorf("recipient is required")
	}
	body.MessagingProduct = "whatsapp"
	body.RecipientType = "individual"

	endpoint := c.apiURL("/" + strings.TrimSpace(phoneNumberID) + "/messages")
	responseBody, err := c.do(ctx, http.MethodPost, endpoint, accessToken, body)
	if err != nil {
		return "", err
	}

	var response struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(responseBody, &response); err != nil {
		return "", fmt.Errorf("decode send response: %w", err)
	}
	if len(response.Messages) == 0 || response.Messages[0].ID == "" {
		return "", fmt.Errorf("meta accepted the request but returned no message id: %s", strings.TrimSpace(string(responseBody)))
	}
	return response.Messages[0].ID, nil
}

func (c *Client) do(ctx context.Context, method, endpoint, accessToken string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.TrimSpace(accessToken) != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute meta request: %w", err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read meta response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, responseBody)
	}
	return responseBody, nil
}

func parseAPIError(status int, body []byte) error {
	var envelope struct {
		Error struct {
			Message   string `json:"message"`
			Type      string `json:"type"`
			Code      int    `json:"code"`
			FBTraceID string `json:"fbtrace_id"`
			ErrorData struct {
				Details string `json:"details"`
			} `json:"error_data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error.Message != "" {
		return &APIError{
			Status:    status,
			Code:      envelope.Error.Code,
			Type:      envelope.Error.Type,
			Message:   envelope.Error.Message,
			Details:   envelope.Error.ErrorData.Details,
			FBTraceID: envelope.Error.FBTraceID,
		}
	}
	return &APIError{
		Status:  status,
		Message: strings.TrimSpace(string(body)),
	}
}

func (c *Client) apiURL(path string) string {
	return c.baseURL + "/" + c.version + path
}

// NormalizeRecipient strips formatting and the leading plus: the Cloud API
// expects digits only, e.g. "2348012345678".
func NormalizeRecipient(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(strings.ToLower(cleaned), "whatsapp:")
	replacer := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "", "+", "")
	return replacer.Replace(cleaned)
}

// NormalizePhone returns E.164 with a leading plus for storage and display.
func NormalizePhone(raw string) string {
	digits := NormalizeRecipient(raw)
	if digits == "" {
		return ""
	}
	return "+" + digits
}
