package twilio

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const defaultTwilioAPIBase = "https://api.twilio.com"

// Client handles communication with the Twilio REST API.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient creates a new Twilio client.
func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{
		baseURL:    defaultTwilioAPIBase,
		httpClient: httpClient,
	}
}

// NewClientWithBaseURL allows overriding the base URL for testing.
func NewClientWithBaseURL(baseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: httpClient,
	}
}

// SendMessageInput contains the parameters needed to send a WhatsApp message via Twilio.
type SendMessageInput struct {
	AccountSID string
	AuthToken  string
	From       string
	To         string
	Body       string
	MediaURL   string
}

// SendMessageResponse represents the JSON response returned by Twilio after queuing a message.
type SendMessageResponse struct {
	SID          string  `json:"sid"`
	DateCreated  string  `json:"date_created"`
	DateUpdated  string  `json:"date_updated"`
	DateSent     *string `json:"date_sent"`
	AccountSID   string  `json:"account_sid"`
	To           string  `json:"to"`
	From         string  `json:"from"`
	Body         string  `json:"body"`
	Status       string  `json:"status"`
	ErrorCode    *int    `json:"error_code"`
	ErrorMessage *string `json:"error_message"`
}

// SendWhatsAppMessage sends an outbound WhatsApp text or media message via Twilio's Messaging API.
func (c *Client) SendWhatsAppMessage(ctx context.Context, input SendMessageInput) (*SendMessageResponse, error) {
	if strings.TrimSpace(input.AccountSID) == "" {
		return nil, fmt.Errorf("twilio account_sid is required")
	}
	if strings.TrimSpace(input.AuthToken) == "" {
		return nil, fmt.Errorf("twilio auth_token is required")
	}
	if strings.TrimSpace(input.From) == "" {
		return nil, fmt.Errorf("sender phone number (from) is required")
	}
	if strings.TrimSpace(input.To) == "" {
		return nil, fmt.Errorf("recipient phone number (to) is required")
	}
	if strings.TrimSpace(input.Body) == "" && strings.TrimSpace(input.MediaURL) == "" {
		return nil, fmt.Errorf("either message body or media_url is required")
	}

	endpoint := fmt.Sprintf("%s/2010-04-01/Accounts/%s/Messages.json", c.baseURL, input.AccountSID)

	data := url.Values{}
	data.Set("From", NormalizeWhatsAppNumber(input.From))
	data.Set("To", NormalizeWhatsAppNumber(input.To))
	if strings.TrimSpace(input.Body) != "" {
		data.Set("Body", input.Body)
	}
	if strings.TrimSpace(input.MediaURL) != "" {
		data.Set("MediaUrl", input.MediaURL)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, fmt.Errorf("create twilio request: %w", err)
	}

	req.SetBasicAuth(input.AccountSID, input.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute twilio request: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read twilio response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var twilioErr struct {
			Code     int    `json:"code"`
			Message  string `json:"message"`
			MoreInfo string `json:"more_info"`
		}
		if jsonErr := json.Unmarshal(bodyBytes, &twilioErr); jsonErr == nil && twilioErr.Message != "" {
			return nil, fmt.Errorf("twilio API error (%d - code %d): %s", resp.StatusCode, twilioErr.Code, twilioErr.Message)
		}
		return nil, fmt.Errorf("twilio API error (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	var response SendMessageResponse
	if err := json.Unmarshal(bodyBytes, &response); err != nil {
		return nil, fmt.Errorf("decode twilio response: %w", err)
	}

	return &response, nil
}

// DownloadMedia fetches inbound media using the Twilio account credentials.
// It is used only by asynchronous media-processing jobs, never by the webhook
// acknowledgement path.
func (c *Client) DownloadMedia(ctx context.Context, accountSID, authToken, mediaURL string) ([]byte, string, error) {
	if strings.TrimSpace(accountSID) == "" || strings.TrimSpace(authToken) == "" {
		return nil, "", fmt.Errorf("twilio media credentials are required")
	}
	if strings.TrimSpace(mediaURL) == "" {
		return nil, "", fmt.Errorf("twilio media url is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("create twilio media request: %w", err)
	}
	req.SetBasicAuth(accountSID, authToken)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("download twilio media: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 25<<20))
	if err != nil {
		return nil, "", fmt.Errorf("read twilio media: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("download twilio media failed (status %d)", resp.StatusCode)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("twilio media download is empty")
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// AccountDetails represents Twilio account verification metadata.
type AccountDetails struct {
	SID          string `json:"sid"`
	FriendlyName string `json:"friendly_name"`
	Status       string `json:"status"`
	Type         string `json:"type"`
}

// VerifyCredentials verifies that the provided Twilio Account SID and Auth Token are valid.
func (c *Client) VerifyCredentials(ctx context.Context, accountSID, authToken string) (*AccountDetails, error) {
	accountSID = strings.TrimSpace(accountSID)
	authToken = strings.TrimSpace(authToken)
	if accountSID == "" {
		return nil, fmt.Errorf("twilio account_sid is required")
	}
	if !strings.HasPrefix(accountSID, "AC") {
		return nil, fmt.Errorf("invalid twilio account_sid: must begin with 'AC'")
	}
	if authToken == "" {
		return nil, fmt.Errorf("twilio auth_token is required")
	}

	endpoint := fmt.Sprintf("%s/2010-04-01/Accounts/%s.json", c.baseURL, accountSID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create verification request: %w", err)
	}

	req.SetBasicAuth(accountSID, authToken)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("verify twilio credentials: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read twilio response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var twilioErr struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if jsonErr := json.Unmarshal(bodyBytes, &twilioErr); jsonErr == nil && twilioErr.Message != "" {
			return nil, fmt.Errorf("twilio authentication failed (code %d): %s", twilioErr.Code, twilioErr.Message)
		}
		return nil, fmt.Errorf("twilio authentication failed (status %d)", resp.StatusCode)
	}

	var details AccountDetails
	if err := json.Unmarshal(bodyBytes, &details); err != nil {
		return nil, fmt.Errorf("decode twilio account details: %w", err)
	}
	return &details, nil
}

// ValidateSignature verifies the X-Twilio-Signature against the request URL and POST parameters.
func ValidateSignature(fullURL string, params map[string]string, expectedSignature, authToken string) bool {
	if strings.TrimSpace(authToken) == "" || strings.TrimSpace(expectedSignature) == "" {
		return false
	}

	// 1. Sort parameter keys lexicographically.
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	// 2. Concatenate URL + key1 + val1 + key2 + val2 ...
	var sb strings.Builder
	sb.WriteString(fullURL)
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString(params[k])
	}

	// 3. HMAC-SHA1 signature using AuthToken.
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(sb.String()))
	calculated := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	// 4. Constant time comparison.
	return subtle.ConstantTimeCompare([]byte(calculated), []byte(expectedSignature)) == 1
}

// ParseWebhookForm parses the application/x-www-form-urlencoded payload sent by Twilio.
func ParseWebhookForm(rawBody []byte) (map[string]string, error) {
	values, err := url.ParseQuery(string(rawBody))
	if err != nil {
		return nil, fmt.Errorf("parse twilio form values: %w", err)
	}

	result := make(map[string]string, len(values))
	for k, v := range values {
		if len(v) > 0 {
			result[k] = v[0]
		}
	}
	return result, nil
}

// NormalizeWhatsAppNumber formats a phone number for Twilio WhatsApp (e.g., "whatsapp:+14155238886").
func NormalizeWhatsAppNumber(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "whatsapp:")
	cleaned = strings.TrimSpace(cleaned)

	// Remove common spacing/dashes
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	cleaned = strings.ReplaceAll(cleaned, "-", "")
	cleaned = strings.ReplaceAll(cleaned, "(", "")
	cleaned = strings.ReplaceAll(cleaned, ")", "")

	if !strings.HasPrefix(cleaned, "+") {
		cleaned = "+" + cleaned
	}
	return "whatsapp:" + cleaned
}

// CleanWhatsAppNumber returns pure E.164 without the "whatsapp:" prefix (e.g. "+14155238886").
func CleanWhatsAppNumber(raw string) string {
	normalized := NormalizeWhatsAppNumber(raw)
	return strings.TrimPrefix(normalized, "whatsapp:")
}
