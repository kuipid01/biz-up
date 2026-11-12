package cloudinary

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/media"
)

const (
	defaultBaseURL     = "https://api.cloudinary.com/v1_1"
	defaultFolder      = "bizup"
	maxResponseBytes   = 1 << 20
	defaultUploadLimit = 5 * time.Minute
)

// Config describes a Cloudinary product environment.
type Config struct {
	CloudName  string
	APIKey     string
	APISecret  string
	Folder     string
	BaseURL    string
	HTTPClient *http.Client
}

// Store uploads public product media to Cloudinary.
type Store struct {
	cloudName string
	apiKey    string
	apiSecret string
	folder    string
	baseURL   string
	client    *http.Client
}

// New returns nil when Cloudinary is not configured, allowing the legacy
// Spaces adapter to remain available as a fallback.
func New(cfg Config) (*Store, error) {
	cloudName := strings.TrimSpace(cfg.CloudName)
	apiKey := strings.TrimSpace(cfg.APIKey)
	apiSecret := strings.TrimSpace(cfg.APISecret)
	configured := cloudName != "" || apiKey != "" || apiSecret != ""
	if !configured {
		return nil, nil
	}
	if cloudName == "" || apiKey == "" || apiSecret == "" {
		return nil, fmt.Errorf("CLOUDINARY_CLOUD_NAME, CLOUDINARY_API_KEY, and CLOUDINARY_API_SECRET must all be set")
	}
	if strings.ContainsAny(cloudName, "/?#") {
		return nil, fmt.Errorf("CLOUDINARY_CLOUD_NAME contains invalid characters")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "https" && !(parsed.Scheme == "http" && isLoopback(parsed.Hostname()))) {
		return nil, fmt.Errorf("Cloudinary base URL must be HTTPS (HTTP is allowed for localhost)")
	}

	folder := strings.Trim(strings.TrimSpace(cfg.Folder), "/")
	if folder == "" {
		folder = defaultFolder
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultUploadLimit}
	}

	return &Store{
		cloudName: cloudName,
		apiKey:    apiKey,
		apiSecret: apiSecret,
		folder:    folder,
		baseURL:   baseURL,
		client:    client,
	}, nil
}

// Upload sends a signed multipart request to Cloudinary and returns the secure
// public URL. Images and videos use their respective Cloudinary resource path.
func (store *Store) Upload(
	ctx context.Context,
	businessID uuid.UUID,
	kind media.Kind,
	data []byte,
	contentType string,
	extension string,
) (string, error) {
	if err := media.ValidateKind(kind); err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", fmt.Errorf("media file is empty")
	}

	folder := store.folder + "/businesses/" + businessID.String() + "/products"
	publicID := uuid.NewString()
	timestamp := time.Now().Unix()
	params := map[string]string{
		"folder":    folder,
		"public_id": publicID,
		"timestamp": strconv.FormatInt(timestamp, 10),
	}
	signature := signParams(params, store.apiSecret)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", publicID+extension)
	if err != nil {
		return "", fmt.Errorf("create Cloudinary file part: %w", err)
	}
	if _, err := part.Write(data); err != nil {
		return "", fmt.Errorf("write Cloudinary file part: %w", err)
	}
	fields := []struct {
		key   string
		value string
	}{
		{"api_key", store.apiKey},
		{"timestamp", params["timestamp"]},
		{"signature", signature},
		{"folder", folder},
		{"public_id", publicID},
	}
	for _, field := range fields {
		if err := writer.WriteField(field.key, field.value); err != nil {
			return "", fmt.Errorf("write Cloudinary form field: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("finish Cloudinary request: %w", err)
	}

	endpoint := store.baseURL + "/" + url.PathEscape(store.cloudName) + "/" + string(kind) + "/upload"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return "", fmt.Errorf("build Cloudinary request: %w", err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Accept", "application/json")

	response, err := store.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("call Cloudinary: %w", err)
	}
	defer response.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("read Cloudinary response: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return "", fmt.Errorf("Cloudinary response exceeded the size limit")
	}

	var result struct {
		SecureURL string `json:"secure_url"`
		URL       string `json:"url"`
		Error     struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &result)

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		message := strings.TrimSpace(result.Error.Message)
		if message == "" {
			message = http.StatusText(response.StatusCode)
		}
		return "", fmt.Errorf("Cloudinary upload failed (%d): %s", response.StatusCode, truncate(message, 300))
	}
	if result.SecureURL == "" {
		if result.URL == "" {
			return "", fmt.Errorf("Cloudinary returned no media URL")
		}
		return result.URL, nil
	}
	return result.SecureURL, nil
}

// Delete destroys an asset that was uploaded but never attached to a product.
// The public id and resource kind are read back from the public URL, and only
// URLs inside this environment's own folder are touched.
func (store *Store) Delete(ctx context.Context, publicURL string) error {
	kind, publicID, err := store.assetFromURL(publicURL)
	if err != nil {
		return err
	}
	timestamp := time.Now().Unix()
	params := map[string]string{
		"public_id":  publicID,
		"timestamp":  strconv.FormatInt(timestamp, 10),
		"invalidate": "true",
	}

	form := url.Values{}
	form.Set("public_id", publicID)
	form.Set("timestamp", params["timestamp"])
	form.Set("invalidate", "true")
	form.Set("api_key", store.apiKey)
	form.Set("signature", signParams(params, store.apiSecret))

	endpoint := store.baseURL + "/" + url.PathEscape(store.cloudName) + "/" + string(kind) + "/destroy"
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		endpoint,
		strings.NewReader(form.Encode()),
	)
	if err != nil {
		return fmt.Errorf("build Cloudinary delete request: %w", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")

	response, err := store.client.Do(request)
	if err != nil {
		return fmt.Errorf("call Cloudinary delete: %w", err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))

	var result struct {
		Result string `json:"result"`
		Error  struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &result)
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		message := strings.TrimSpace(result.Error.Message)
		if message == "" {
			message = http.StatusText(response.StatusCode)
		}
		return fmt.Errorf("Cloudinary delete failed (%d): %s", response.StatusCode, truncate(message, 300))
	}
	return nil
}

// assetFromURL extracts the resource kind and public id from a Cloudinary URL,
// refusing anything outside the folder this store writes to.
func (store *Store) assetFromURL(publicURL string) (media.Kind, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil {
		return "", "", fmt.Errorf("invalid media URL")
	}
	path := strings.TrimPrefix(parsed.Path, "/")
	index := strings.LastIndex(path, "/upload/")
	if index < 0 {
		return "", "", fmt.Errorf("media URL is not a Cloudinary asset")
	}
	// The resource kind is the path segment right before /upload/.
	prefix := path[:index]
	segment := prefix
	if slash := strings.LastIndex(prefix, "/"); slash >= 0 {
		segment = prefix[slash+1:]
	}
	kind := media.Kind(segment)
	if err := media.ValidateKind(kind); err != nil {
		return "", "", err
	}
	asset := path[index+len("/upload/"):]
	// Drop a transformation/version segment such as `v1794485337/`.
	if segment, rest, found := strings.Cut(asset, "/"); found && strings.HasPrefix(segment, "v") {
		if _, convErr := strconv.Atoi(strings.TrimPrefix(segment, "v")); convErr == nil {
			asset = rest
		}
	}
	if dot := strings.LastIndex(asset, "."); dot > strings.LastIndex(asset, "/") {
		asset = asset[:dot]
	}
	folder := store.folder + "/"
	if !strings.HasPrefix(asset, folder) {
		return "", "", fmt.Errorf("media URL is outside this store's folder")
	}
	return kind, asset, nil
}

func signParams(params map[string]string, apiSecret string) string {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var payload strings.Builder
	for index, key := range keys {
		if index > 0 {
			payload.WriteByte('&')
		}
		payload.WriteString(key)
		payload.WriteByte('=')
		payload.WriteString(params[key])
	}
	payload.WriteString(apiSecret)
	sum := sha1.Sum([]byte(payload.String()))
	return hex.EncodeToString(sum[:])
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
