// Package meta implements the WhatsApp Cloud API (Meta Graph API) calls Biztika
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

// WABAPhoneNumbers lists the phone numbers that belong to a WhatsApp Business
// Account. It proves the account ID is real and which numbers it owns, so a
// caller can check that a phone number ID belongs before using it.
func (c *Client) WABAPhoneNumbers(ctx context.Context, wabaID, accessToken string) ([]PhoneNumberDetails, error) {
	if strings.TrimSpace(wabaID) == "" {
		return nil, fmt.Errorf("waba_id is required")
	}
	if strings.TrimSpace(accessToken) == "" {
		return nil, fmt.Errorf("access token is required")
	}

	endpoint := c.apiURL("/" + strings.TrimSpace(wabaID) + "/phone_numbers?fields=id,display_phone_number,verified_name")
	body, err := c.do(ctx, http.MethodGet, endpoint, accessToken, nil)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Data []PhoneNumberDetails `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode waba phone numbers: %w", err)
	}
	return payload.Data, nil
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

// SendInteractive sends reply buttons or a list message. Meta only accepts
// interactive messages inside the 24 hour customer service window.
func (c *Client) SendInteractive(ctx context.Context, phoneNumberID, accessToken, to string, message *InteractiveMessage) (string, error) {
	interactive, err := buildInteractive(message)
	if err != nil {
		return "", err
	}

	return c.send(ctx, phoneNumberID, accessToken, sendRequest{
		RecipientType: "individual",
		To:            NormalizeRecipient(to),
		Type:          "interactive",
		Interactive:   interactive,
	})
}

func buildInteractive(message *InteractiveMessage) (*interactiveObject, error) {
	if message == nil {
		return nil, fmt.Errorf("interactive message is required")
	}

	body := strings.TrimSpace(message.Body)
	if body == "" {
		return nil, fmt.Errorf("interactive body is required")
	}
	if len(body) > 1024 {
		return nil, fmt.Errorf("interactive body must be 1024 characters or fewer")
	}

	header := strings.TrimSpace(message.Header)
	if len(header) > 60 {
		return nil, fmt.Errorf("interactive header must be 60 characters or fewer")
	}
	footer := strings.TrimSpace(message.Footer)
	if len(footer) > 60 {
		return nil, fmt.Errorf("interactive footer must be 60 characters or fewer")
	}

	result := &interactiveObject{
		Type: strings.ToLower(strings.TrimSpace(message.Type)),
		Body: &interactiveText{Text: body},
	}
	if header != "" {
		result.Header = &interactiveHeader{Type: "text", Text: header}
	}
	if footer != "" {
		result.Footer = &interactiveText{Text: footer}
	}

	switch result.Type {
	case "buttons", "button":
		result.Type = "button"
		if len(message.Buttons) == 0 {
			return nil, fmt.Errorf("interactive button messages require at least one button")
		}
		if len(message.Buttons) > 3 {
			return nil, fmt.Errorf("interactive button messages support at most three buttons")
		}
		buttons := make([]interactiveReplyButton, 0, len(message.Buttons))
		for _, button := range message.Buttons {
			id := strings.TrimSpace(button.ID)
			title := strings.TrimSpace(button.Title)
			if id == "" || title == "" {
				return nil, fmt.Errorf("each interactive button requires an id and title")
			}
			if len(id) > 256 {
				return nil, fmt.Errorf("interactive button id must be 256 characters or fewer")
			}
			if len(title) > 20 {
				return nil, fmt.Errorf("interactive button title %q must be 20 characters or fewer", title)
			}
			buttons = append(buttons, interactiveReplyButton{
				Type:  "reply",
				Reply: interactiveID{ID: id, Title: title},
			})
		}
		result.Action = &interactiveAction{Buttons: buttons}

	case "list":
		buttonText := strings.TrimSpace(message.ButtonText)
		if buttonText == "" {
			return nil, fmt.Errorf("interactive list messages require button_text")
		}
		if len(buttonText) > 20 {
			return nil, fmt.Errorf("interactive list button_text must be 20 characters or fewer")
		}
		if len(message.Sections) == 0 {
			return nil, fmt.Errorf("interactive list messages require at least one section")
		}
		if len(message.Sections) > 10 {
			return nil, fmt.Errorf("interactive list messages support at most ten sections")
		}
		sections := make([]interactiveSection, 0, len(message.Sections))
		totalRows := 0
		for _, section := range message.Sections {
			if len(section.Rows) == 0 {
				return nil, fmt.Errorf("each interactive list section requires at least one row")
			}
			if len(section.Rows) > 10 {
				return nil, fmt.Errorf("interactive list sections support at most ten rows")
			}
			rows := make([]interactiveRow, 0, len(section.Rows))
			for _, row := range section.Rows {
				id := strings.TrimSpace(row.ID)
				title := strings.TrimSpace(row.Title)
				if id == "" || title == "" {
					return nil, fmt.Errorf("each interactive list row requires an id and title")
				}
				if len(id) > 200 {
					return nil, fmt.Errorf("interactive list row id must be 200 characters or fewer")
				}
				if len(title) > 24 {
					return nil, fmt.Errorf("interactive list row title %q must be 24 characters or fewer", title)
				}
				description := strings.TrimSpace(row.Description)
				if len(description) > 72 {
					return nil, fmt.Errorf("interactive list row description must be 72 characters or fewer")
				}
				rows = append(rows, interactiveRow{ID: id, Title: title, Description: description})
				totalRows++
			}
			if totalRows > 10 {
				return nil, fmt.Errorf("interactive list messages support at most ten rows in total")
			}
			sections = append(sections, interactiveSection{
				Title: strings.TrimSpace(section.Title),
				Rows:  rows,
			})
		}
		result.Action = &interactiveAction{Button: buttonText, Sections: sections}

	default:
		return nil, fmt.Errorf("unsupported interactive message type %q: use \"buttons\" or \"list\"", message.Type)
	}

	return result, nil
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

// IsTemplateNotApproved reports whether Meta refused a template send
// because the template is not approved yet (still pending review, rejected,
// paused, or missing). Callers log a clear warning for this case instead of
// a bare provider error, so operators can tell "waiting for Meta" apart
// from a real send failure.
func IsTemplateNotApproved(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		text := strings.ToLower(apiErr.Message + " " + apiErr.Details)
		if strings.Contains(text, "not approved") || strings.Contains(text, "not found") ||
			strings.Contains(text, "pending") || strings.Contains(text, "paused") ||
			strings.Contains(text, "rejected") || strings.Contains(text, "does not exist") ||
			strings.Contains(text, "template") && (strings.Contains(text, "not") || strings.Contains(text, "no such")) {
			return true
		}
		// Meta codes for a missing or unapproved template on send.
		if apiErr.Code == 132000 || apiErr.Code == 132001 || apiErr.Code == 132005 || apiErr.Code == 132007 {
			return true
		}
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "not approved") || strings.Contains(text, "132000") ||
		strings.Contains(text, "132001") || strings.Contains(text, "132005")
}

// SubscribeApp subscribes Biztika's app to a customer's WhatsApp Business Account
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
	MessagingProduct string             `json:"messaging_product"`
	RecipientType    string             `json:"recipient_type,omitempty"`
	To               string             `json:"to,omitempty"`
	Type             string             `json:"type,omitempty"`
	Text             *textObject        `json:"text,omitempty"`
	Template         *templateObject    `json:"template,omitempty"`
	Image            *mediaObject       `json:"image,omitempty"`
	Video            *mediaObject       `json:"video,omitempty"`
	Audio            *mediaObject       `json:"audio,omitempty"`
	Document         *mediaObject       `json:"document,omitempty"`
	Interactive      *interactiveObject `json:"interactive,omitempty"`
}

// InteractiveButton is a reply button in an interactive button message.
type InteractiveButton struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// InteractiveRow is a selectable row in an interactive list section.
type InteractiveRow struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// InteractiveSection groups list rows under an optional title.
type InteractiveSection struct {
	Title string           `json:"title,omitempty"`
	Rows  []InteractiveRow `json:"rows"`
}

// InteractiveMessage describes an outbound interactive message. Type is
// "buttons" or "list"; Body is required for both.
type InteractiveMessage struct {
	Type       string               `json:"type"`
	Body       string               `json:"body"`
	Header     string               `json:"header,omitempty"`
	Footer     string               `json:"footer,omitempty"`
	Buttons    []InteractiveButton  `json:"buttons,omitempty"`
	ButtonText string               `json:"button_text,omitempty"`
	Sections   []InteractiveSection `json:"sections,omitempty"`
}

type interactiveObject struct {
	Type   string             `json:"type"`
	Header *interactiveHeader `json:"header,omitempty"`
	Body   *interactiveText   `json:"body"`
	Footer *interactiveText   `json:"footer,omitempty"`
	Action *interactiveAction `json:"action"`
}

type interactiveHeader struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type interactiveText struct {
	Text string `json:"text"`
}

type interactiveAction struct {
	Buttons  []interactiveReplyButton `json:"buttons,omitempty"`
	Button   string                   `json:"button,omitempty"`
	Sections []interactiveSection     `json:"sections,omitempty"`
}

type interactiveReplyButton struct {
	Type  string        `json:"type"`
	Reply interactiveID `json:"reply"`
}

type interactiveID struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type interactiveSection struct {
	Title string           `json:"title,omitempty"`
	Rows  []interactiveRow `json:"rows"`
}

type interactiveRow struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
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
