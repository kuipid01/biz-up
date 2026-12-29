package whatsapp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"mime"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

// ConnectMetaRequest links a business to a WhatsApp Cloud API phone number.
// During phase 1 this is a Meta test number; the same call works for a
// production number once the app is reviewed.
type ConnectMetaRequest struct {
	BusinessID     uuid.UUID `json:"business_id"`
	PhoneNumberID  string    `json:"phone_number_id"`
	AccessToken    string    `json:"access_token"`
	WABAID         string    `json:"waba_id,omitempty"`
	DisplayName    string    `json:"display_name,omitempty"`
	WebhookBaseURL string    `json:"webhook_base_url,omitempty"`
}

type ConnectMetaResponse struct {
	ConnectionID  uuid.UUID `json:"connection_id"`
	BusinessID    uuid.UUID `json:"business_id"`
	Provider      string    `json:"provider"`
	PhoneNumber   string    `json:"phone_number"`
	PhoneNumberID string    `json:"phone_number_id"`
	WABAID        string    `json:"waba_id,omitempty"`
	DisplayName   string    `json:"display_name"`
	WebhookURL    string    `json:"webhook_url"`
	Status        string    `json:"status"`
}

type MetaStatusResponse struct {
	IsConnected            bool       `json:"is_connected"`
	ConnectionID           *uuid.UUID `json:"connection_id,omitempty"`
	PhoneNumber            string     `json:"phone_number,omitempty"`
	PhoneNumberID          string     `json:"phone_number_id,omitempty"`
	WABAID                 string     `json:"waba_id,omitempty"`
	DisplayName            string     `json:"display_name,omitempty"`
	WebhookURL             string     `json:"webhook_url,omitempty"`
	Status                 string     `json:"status,omitempty"`
	IsTestNumber           bool       `json:"is_test_number,omitempty"`
	AppID                  string     `json:"app_id,omitempty"`
	EmbeddedSignupConfigID string     `json:"embedded_signup_config_id,omitempty"`
	EmbeddedSignupReady    bool       `json:"embedded_signup_ready"`
	TokenExpiresAt         string     `json:"token_expires_at,omitempty"`
	TokenState             string     `json:"token_state,omitempty"`
	NeedsReconnect         bool       `json:"needs_reconnect,omitempty"`
	// ManualConnectAllowed tells the dashboard whether the signed-in account
	// may use the developer-only manual connection form.
	ManualConnectAllowed bool `json:"manual_connect_allowed"`
	// Templates lists the four Biztika utility templates on the store
	// account with their Meta status (PENDING, APPROVED, REJECTED, PAUSED),
	// or MISSING when Meta has no template with that name yet. It is empty
	// until the store connects WhatsApp. A live list failure yields an
	// empty list, never an error: settings must still load.
	Templates []MetaTemplateStatus `json:"templates,omitempty"`
}

// MetaTemplateStatus is one Biztika template and its Meta review state.
type MetaTemplateStatus struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Category string `json:"category,omitempty"`
}

// ConnectMetaManualRequest is the developer-only manual connection. It takes
// exactly the three Meta values and nothing else: the phone details are
// discovered from Meta and the business comes from the signed-in workspace.
type ConnectMetaManualRequest struct {
	BusinessID    uuid.UUID `json:"-"`
	AccessToken   string    `json:"access_token"`
	WABAID        string    `json:"waba_id"`
	PhoneNumberID string    `json:"phone_number_id"`
}

// ConnectMetaEmbeddedRequest connects a merchant through Meta's Embedded
// Signup popup. The browser returns a one-time code plus the customer's WABA and
// phone number IDs; the code is exchanged server-side for a business token.
type ConnectMetaEmbeddedRequest struct {
	BusinessID     uuid.UUID `json:"business_id"`
	FacebookUserID string    `json:"facebook_user_id,omitempty"`
	Code           string    `json:"code"`
	WABAID         string    `json:"waba_id"`
	PhoneNumberID  string    `json:"phone_number_id"`
	Mode           string    `json:"mode,omitempty"`
	DisplayName    string    `json:"display_name,omitempty"`
	PIN            string    `json:"pin,omitempty"`
}

type ConnectMetaEmbeddedResponse struct {
	ConnectMetaResponse
	Mode       string `json:"mode"`
	Onboarding string `json:"onboarding"`
}

// MetaWebhookResult summarises what a webhook batch contained.
type MetaWebhookResult struct {
	Messages int `json:"messages"`
	Statuses int `json:"statuses"`
	Skipped  int `json:"skipped"`
}

// SetMetaConfig installs the Meta app credentials. The default business ID is
// used only to attach the very first inbound webhook when no connection exists
// yet, which keeps local testing to a single env value.
func (s *Service) SetMetaConfig(appSecret, verifyToken, graphVersion, defaultBusinessID, publicBaseURL string) {
	s.metaAppSecret = strings.TrimSpace(appSecret)
	s.metaVerifyToken = strings.TrimSpace(verifyToken)
	s.metaDefaultBusinessID = strings.TrimSpace(defaultBusinessID)
	s.publicBaseURL = strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if s.metaClient != nil {
		s.metaClient.SetVersion(graphVersion)
	}
}

// SetMetaApp installs the app ID and Facebook Login for Business configuration
// used to launch Embedded Signup in the browser.
func (s *Service) SetMetaApp(appID, embeddedSignupConfigID string) {
	s.metaAppID = strings.TrimSpace(appID)
	s.metaEmbeddedSignupConfigID = strings.TrimSpace(embeddedSignupConfigID)
}

func (s *Service) SetPublicWebURL(publicWebURL string) {
	s.publicWebURL = strings.TrimRight(strings.TrimSpace(publicWebURL), "/")
}

// SetMediaStore lets inbound WhatsApp images and videos be copied into Biztika's
// own storage instead of linking to Meta's short-lived media URLs.
func (s *Service) SetMediaStore(store media.Store) {
	s.mediaStore = store
}

// MetaVerifyToken is the value Meta must echo during webhook subscription.
func (s *Service) MetaVerifyToken() string {
	return s.metaVerifyToken
}

// VerifyMetaChallenge validates Meta's subscription handshake.
func (s *Service) VerifyMetaChallenge(mode, token, challenge string) bool {
	return meta.VerifyChallenge(mode, token, s.metaVerifyToken, challenge)
}

// MetaWebhookURL is the callback URL to paste into the Meta app dashboard.
func (s *Service) MetaWebhookURL() string {
	return metaWebhookURL(s.publicBaseURL)
}

// ValidateMetaSignature verifies X-Hub-Signature-256 against the raw body.
func (s *Service) ValidateMetaSignature(rawBody []byte, signatureHeader string) bool {
	return meta.ValidateSignature(rawBody, signatureHeader, s.metaAppSecret)
}

// ConnectMeta verifies the credentials against Meta and stores the connection.
func (s *Service) ConnectMeta(ctx context.Context, req ConnectMetaRequest) (*ConnectMetaResponse, error) {
	if req.BusinessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	phoneNumberID := strings.TrimSpace(req.PhoneNumberID)
	accessToken := strings.TrimSpace(req.AccessToken)
	if phoneNumberID == "" {
		return nil, apperrors.Invalid(fmt.Errorf("phone_number_id is required"))
	}
	if accessToken == "" {
		return nil, apperrors.Invalid(fmt.Errorf("access_token is required"))
	}
	if s.metaClient == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("meta whatsapp client is not configured"))
	}

	// Live check: proves the token belongs to the app and the phone number ID
	// exists before anything is stored.
	details, err := s.metaClient.PhoneNumber(ctx, phoneNumberID, accessToken)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("could not verify meta whatsapp phone number: %w", err))
	}

	phoneNumber := meta.NormalizePhone(details.DisplayPhoneNumber)
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(details.VerifiedName)
	}
	if displayName == "" {
		displayName = "WhatsApp"
	}
	wabaID := strings.TrimSpace(req.WABAID)

	webhookURL := metaWebhookURL(req.WebhookBaseURL)
	if strings.TrimSpace(req.WebhookBaseURL) == "" {
		webhookURL = s.MetaWebhookURL()
	}

	conn, err := s.saveMetaConnection(ctx, req.BusinessID, phoneNumber, phoneNumberID, wabaID, webhookURL, displayName, map[string]any{
		"verified_name":    strings.TrimSpace(details.VerifiedName),
		"quality_rating":   strings.TrimSpace(details.QualityRating),
		"waba_id":          wabaID,
		"is_test_number":   wabaID == "",
		"auto_provisioned": false,
		"token_state":      "unknown",
	})
	if err != nil {
		return nil, err
	}

	if err := s.storeMetaToken(ctx, conn.ID, accessToken); err != nil {
		return nil, err
	}

	return connectMetaResponse(conn), nil
}

// ConnectMetaManual is the developer-only manual connection. It checks the
// WABA owns the supplied phone number, subscribes Biztika's Meta app to that
// account so webhooks reach this server, then stores the connection using the
// same encrypted credential path as every other Meta connection.
func (s *Service) ConnectMetaManual(ctx context.Context, req ConnectMetaManualRequest) (*ConnectMetaResponse, error) {
	if req.BusinessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	accessToken := strings.TrimSpace(req.AccessToken)
	wabaID := strings.TrimSpace(req.WABAID)
	phoneNumberID := strings.TrimSpace(req.PhoneNumberID)
	if accessToken == "" {
		return nil, apperrors.Invalid(fmt.Errorf("access_token is required"))
	}
	if wabaID == "" {
		return nil, apperrors.Invalid(fmt.Errorf("waba_id is required"))
	}
	if phoneNumberID == "" {
		return nil, apperrors.Invalid(fmt.Errorf("phone_number_id is required"))
	}
	if s.metaClient == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("meta whatsapp client is not configured"))
	}

	// One call checks the token and the WABA, and proves the supplied phone
	// number actually belongs to that account. Nothing is subscribed or stored
	// for a number the WABA does not own.
	numbers, err := s.metaClient.WABAPhoneNumbers(ctx, wabaID, accessToken)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("could not read WhatsApp Business Account %s: %w", wabaID, err))
	}
	var number *meta.PhoneNumberDetails
	for i := range numbers {
		if strings.TrimSpace(numbers[i].ID) == phoneNumberID {
			number = &numbers[i]
			break
		}
	}
	if number == nil {
		return nil, apperrors.Invalid(fmt.Errorf("phone number ID %s does not belong to WhatsApp Business Account %s", phoneNumberID, wabaID))
	}

	// Subscribing the WABA is what makes Meta deliver webhooks to Biztika. It is
	// done before saving so a connection that cannot receive messages is never
	// stored as working.
	if err := s.metaClient.SubscribeApp(ctx, wabaID, accessToken); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("subscribe Biztika to WhatsApp Business Account %s: %w", wabaID, err))
	}

	phoneNumber := meta.NormalizePhone(number.DisplayPhoneNumber)
	displayName := strings.TrimSpace(number.VerifiedName)
	if displayName == "" {
		displayName = "WhatsApp"
	}

	conn, err := s.saveMetaConnection(ctx, req.BusinessID, phoneNumber, phoneNumberID, wabaID, s.MetaWebhookURL(), displayName, map[string]any{
		"verified_name":  strings.TrimSpace(number.VerifiedName),
		"waba_id":        wabaID,
		"is_test_number": false,
		"onboarding":     "manual",
		"token_state":    "ok",
		"subscribed_at":  s.now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return nil, err
	}

	if err := s.storeMetaToken(ctx, conn.ID, accessToken); err != nil {
		return nil, err
	}

	// Developer-manual connections get the same template auto-create.
	go s.EnsureBiztikaTemplates(context.Background(), wabaID, accessToken)

	return connectMetaResponse(conn), nil
}

// saveMetaConnection creates or refreshes the single Meta Cloud connection for
// a business. Every Meta onboarding path persists through here so the stored
// shape stays identical.
func (s *Service) saveMetaConnection(
	ctx context.Context,
	businessID uuid.UUID,
	phoneNumber, phoneNumberID, wabaID, webhookURL, displayName string,
	metadata map[string]any,
) (*models.ChannelConnection, error) {
	raw, err := json.Marshal(metadata)
	if err != nil {
		return nil, fmt.Errorf("encode meta connection metadata: %w", err)
	}

	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderMetaCloud)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		conn = &models.ChannelConnection{
			ID:                uuid.New(),
			BusinessID:        businessID,
			ChannelType:       models.ChannelTypeWhatsApp,
			Provider:          ProviderMetaCloud,
			PhoneNumber:       phoneNumber,
			PhoneNumberID:     phoneNumberID,
			BusinessAccountID: wabaID,
			WebhookURL:        webhookURL,
			DisplayName:       displayName,
			Status:            models.ChannelConnectionStatusConnected,
			Metadata:          models.JSONB(raw),
		}
		if err := s.repository.CreateConnection(ctx, conn); err != nil {
			return nil, fmt.Errorf("create meta whatsapp connection: %w", err)
		}
		return conn, nil
	}

	conn.PhoneNumber = phoneNumber
	conn.PhoneNumberID = phoneNumberID
	conn.BusinessAccountID = wabaID
	conn.WebhookURL = webhookURL
	conn.DisplayName = displayName
	conn.Status = models.ChannelConnectionStatusConnected
	conn.Metadata = models.JSONB(raw)
	if err := s.repository.UpdateConnection(ctx, conn); err != nil {
		return nil, fmt.Errorf("update meta whatsapp connection: %w", err)
	}
	return conn, nil
}

func connectMetaResponse(conn *models.ChannelConnection) *ConnectMetaResponse {
	return &ConnectMetaResponse{
		ConnectionID:  conn.ID,
		BusinessID:    conn.BusinessID,
		Provider:      conn.Provider,
		PhoneNumber:   conn.PhoneNumber,
		PhoneNumberID: conn.PhoneNumberID,
		WABAID:        conn.BusinessAccountID,
		DisplayName:   conn.DisplayName,
		WebhookURL:    conn.WebhookURL,
		Status:        string(conn.Status),
	}
}

// ConnectMetaEmbedded onboards a merchant through Embedded Signup: it exchanges
// the one-time code, subscribes our app to their WABA, registers their number
// for standard Cloud API use (coexistence numbers are already registered) and
// stores the resulting connection.
func (s *Service) ConnectMetaEmbedded(ctx context.Context, req ConnectMetaEmbeddedRequest) (*ConnectMetaEmbeddedResponse, error) {
	if req.BusinessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	code := strings.TrimSpace(req.Code)
	wabaID := strings.TrimSpace(req.WABAID)
	phoneNumberID := strings.TrimSpace(req.PhoneNumberID)
	if code == "" {
		return nil, apperrors.Invalid(fmt.Errorf("embedded signup code is required"))
	}
	if wabaID == "" || phoneNumberID == "" {
		return nil, apperrors.Invalid(fmt.Errorf("waba_id and phone_number_id are required"))
	}
	if s.metaClient == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("meta whatsapp client is not configured"))
	}
	if s.metaAppID == "" || s.metaAppSecret == "" {
		return nil, apperrors.Unavailable(fmt.Errorf("meta app credentials are not configured"))
	}

	token, err := s.metaClient.ExchangeCode(ctx, s.metaAppID, s.metaAppSecret, code)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("exchange embedded signup code: %w", err))
	}
	accessToken := token.AccessToken

	if err := s.metaClient.SubscribeApp(ctx, wabaID, accessToken); err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("subscribe app to whatsapp account: %w", err))
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "coexistence" {
		mode = "standard"
	}
	if mode == "standard" {
		pin := strings.TrimSpace(req.PIN)
		if pin == "" {
			pin, err = generateMetaPIN()
			if err != nil {
				return nil, fmt.Errorf("generate whatsapp two-step pin: %w", err)
			}
		}
		if err := s.metaClient.RegisterPhoneNumber(ctx, phoneNumberID, accessToken, pin); err != nil {
			return nil, apperrors.Invalid(fmt.Errorf("register whatsapp phone number: %w", err))
		}
	}

	details, err := s.metaClient.PhoneNumber(ctx, phoneNumberID, accessToken)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("could not verify meta whatsapp phone number: %w", err))
	}

	phoneNumber := meta.NormalizePhone(details.DisplayPhoneNumber)
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(details.VerifiedName)
	}
	if displayName == "" {
		displayName = "WhatsApp"
	}

	tokenExpiresAt := ""
	if token.ExpiresIn > 0 {
		tokenExpiresAt = s.now().UTC().Add(time.Duration(token.ExpiresIn) * time.Second).Format(time.RFC3339)
	}
	metadata, _ := json.Marshal(map[string]any{
		"verified_name":    strings.TrimSpace(details.VerifiedName),
		"quality_rating":   strings.TrimSpace(details.QualityRating),
		"waba_id":          wabaID,
		"is_test_number":   false,
		"onboarding":       "embedded_signup",
		"mode":             mode,
		"token_state":      "ok",
		"token_expires_at": tokenExpiresAt,
		"token_created_at": s.now().UTC().Format(time.RFC3339),
	})

	conn, err := s.repository.ByBusinessAndProvider(ctx, req.BusinessID, ProviderMetaCloud)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		conn = &models.ChannelConnection{
			ID:                uuid.New(),
			BusinessID:        req.BusinessID,
			ChannelType:       models.ChannelTypeWhatsApp,
			Provider:          ProviderMetaCloud,
			PhoneNumber:       phoneNumber,
			PhoneNumberID:     phoneNumberID,
			BusinessAccountID: wabaID,
			WebhookURL:        s.MetaWebhookURL(),
			DisplayName:       displayName,
			Status:            models.ChannelConnectionStatusConnected,
			Metadata:          models.JSONB(metadata),
		}
		if err := s.repository.CreateConnection(ctx, conn); err != nil {
			return nil, fmt.Errorf("create meta whatsapp connection: %w", err)
		}
	} else {
		conn.PhoneNumber = phoneNumber
		conn.PhoneNumberID = phoneNumberID
		conn.BusinessAccountID = wabaID
		conn.WebhookURL = s.MetaWebhookURL()
		conn.DisplayName = displayName
		conn.Status = models.ChannelConnectionStatusConnected
		conn.Metadata = models.JSONB(metadata)
		if err := s.repository.UpdateConnection(ctx, conn); err != nil {
			return nil, fmt.Errorf("update meta whatsapp connection: %w", err)
		}
	}

	if err := s.storeMetaToken(ctx, conn.ID, accessToken); err != nil {
		return nil, err
	}
	if fbUserID := strings.TrimSpace(req.FacebookUserID); fbUserID != "" {
		if err := s.storeMetaUserID(ctx, conn.ID, fbUserID); err != nil {
			return nil, err
		}
	}

	// Create the four Biztika utility templates on the store's account in
	// the background. Signup must not wait for Meta, and a template failure
	// must never fail the connection. Meta reviews each template before it
	// can send; until approval the in-window reply path still works.
	go s.EnsureBiztikaTemplates(context.Background(), wabaID, accessToken)

	return &ConnectMetaEmbeddedResponse{
		ConnectMetaResponse: ConnectMetaResponse{
			ConnectionID:  conn.ID,
			BusinessID:    conn.BusinessID,
			Provider:      conn.Provider,
			PhoneNumber:   conn.PhoneNumber,
			PhoneNumberID: conn.PhoneNumberID,
			WABAID:        conn.BusinessAccountID,
			DisplayName:   conn.DisplayName,
			WebhookURL:    conn.WebhookURL,
			Status:        string(conn.Status),
		},
		Mode:       mode,
		Onboarding: "embedded_signup",
	}, nil
}

const metaTokenRefreshWindow = 7 * 24 * time.Hour

func metaConnMetadata(conn *models.ChannelConnection) map[string]any {
	metadata := map[string]any{}
	if len(conn.Metadata) > 0 {
		_ = json.Unmarshal([]byte(conn.Metadata), &metadata)
	}
	return metadata
}

func (s *Service) updateMetaMetadata(ctx context.Context, conn *models.ChannelConnection, updates map[string]any) error {
	metadata := metaConnMetadata(conn)
	for key, value := range updates {
		metadata[key] = value
	}
	raw, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("encode meta connection metadata: %w", err)
	}
	conn.Metadata = models.JSONB(raw)
	return s.repository.UpdateConnection(ctx, conn)
}

// RefreshExpiringMetaTokens renews business tokens that are inside the refresh
// window. Tokens already marked needs_reconnect are skipped: Meta requires the
// merchant to re-authorize those through Embedded Signup.
func (s *Service) RefreshExpiringMetaTokens(ctx context.Context) (refreshed, failed int) {
	connections, err := s.repository.ListByProvider(ctx, ProviderMetaCloud)
	if err != nil {
		return 0, 0
	}

	for i := range connections {
		conn := &connections[i]
		if conn.Status != models.ChannelConnectionStatusConnected {
			continue
		}

		metadata := metaConnMetadata(conn)
		if needsReconnect, _ := metadata["needs_reconnect"].(bool); needsReconnect {
			continue
		}
		expiresAt, _ := metadata["token_expires_at"].(string)
		if expiresAt == "" {
			continue
		}
		expiry, err := time.Parse(time.RFC3339, expiresAt)
		if err != nil || s.now().Add(metaTokenRefreshWindow).Before(expiry) {
			continue
		}

		if err := s.refreshMetaToken(ctx, conn); err != nil {
			failed++
			continue
		}
		refreshed++
	}
	return refreshed, failed
}

func (s *Service) refreshMetaToken(ctx context.Context, conn *models.ChannelConnection) error {
	credential, err := s.repository.GetCredential(ctx, conn.ID, models.ChannelCredentialTypeAccessToken)
	if err != nil {
		return fmt.Errorf("load meta access token: %w", err)
	}
	if credential == nil || strings.TrimSpace(credential.ValueEncrypted) == "" {
		_ = s.markMetaReconnect(ctx, conn, fmt.Errorf("meta access token is missing"))
		return fmt.Errorf("meta access token is missing")
	}
	if s.metaClient == nil || s.metaAppID == "" || s.metaAppSecret == "" {
		return fmt.Errorf("meta app credentials are not configured")
	}

	currentToken, err := s.decryptCredential(credential.ValueEncrypted)
	if err != nil {
		_ = s.markMetaReconnect(ctx, conn, fmt.Errorf("decrypt meta access token: %w", err))
		return fmt.Errorf("decrypt meta access token: %w", err)
	}

	token, err := s.metaClient.RefreshToken(ctx, s.metaAppID, s.metaAppSecret, currentToken)
	if err != nil {
		_ = s.markMetaReconnect(ctx, conn, err)
		return err
	}

	encryptedNewToken, err := s.encryptCredential(token.AccessToken)
	if err != nil {
		return fmt.Errorf("encrypt refreshed meta token: %w", err)
	}

	credential.ValueEncrypted = encryptedNewToken
	if len(token.AccessToken) >= 4 {
		credential.Last4 = token.AccessToken[len(token.AccessToken)-4:]
	}
	if err := s.repository.UpdateCredential(ctx, credential); err != nil {
		return fmt.Errorf("store refreshed meta token: %w", err)
	}

	updates := map[string]any{
		"token_state":        "ok",
		"needs_reconnect":    false,
		"last_token_error":   "",
		"token_refreshed_at": s.now().UTC().Format(time.RFC3339),
	}
	if token.ExpiresIn > 0 {
		updates["token_expires_at"] = s.now().UTC().Add(time.Duration(token.ExpiresIn) * time.Second).Format(time.RFC3339)
	} else {
		// The renewed token does not expire; clear the stale deadline so it is
		// not refreshed on every pass.
		updates["token_expires_at"] = ""
	}
	return s.updateMetaMetadata(ctx, conn, updates)
}

func (s *Service) markMetaReconnect(ctx context.Context, conn *models.ChannelConnection, cause error) error {
	message := ""
	if cause != nil {
		message = cause.Error()
	}
	if len(message) > 300 {
		message = message[:300]
	}
	return s.updateMetaMetadata(ctx, conn, map[string]any{
		"token_state":      "expired",
		"needs_reconnect":  true,
		"last_token_error": message,
	})
}

func generateMetaPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()+100000), nil
}

// MetaStatus returns the Cloud API connection for a business.
func (s *Service) MetaStatus(ctx context.Context, businessID uuid.UUID) (*MetaStatusResponse, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderMetaCloud)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return &MetaStatusResponse{
			IsConnected:            false,
			WebhookURL:             s.MetaWebhookURL(),
			AppID:                  s.metaAppID,
			EmbeddedSignupConfigID: s.metaEmbeddedSignupConfigID,
			EmbeddedSignupReady:    s.metaAppID != "" && s.metaEmbeddedSignupConfigID != "",
		}, nil
	}

	metadata := metaConnMetadata(conn)
	isTest, _ := metadata["is_test_number"].(bool)
	tokenExpiresAt, _ := metadata["token_expires_at"].(string)
	tokenState, _ := metadata["token_state"].(string)
	needsReconnect, _ := metadata["needs_reconnect"].(bool)

	templates := s.biztikaTemplateStatuses(ctx, conn)

	return &MetaStatusResponse{
		IsConnected:            conn.Status == models.ChannelConnectionStatusConnected,
		ConnectionID:           &conn.ID,
		PhoneNumber:            conn.PhoneNumber,
		PhoneNumberID:          conn.PhoneNumberID,
		WABAID:                 conn.BusinessAccountID,
		DisplayName:            conn.DisplayName,
		WebhookURL:             conn.WebhookURL,
		Status:                 string(conn.Status),
		IsTestNumber:           isTest,
		AppID:                  s.metaAppID,
		EmbeddedSignupConfigID: s.metaEmbeddedSignupConfigID,
		EmbeddedSignupReady:    s.metaAppID != "" && s.metaEmbeddedSignupConfigID != "",
		TokenExpiresAt:         tokenExpiresAt,
		TokenState:             tokenState,
		NeedsReconnect:         needsReconnect,
		Templates:              templates,
	}, nil
}

// DisconnectMeta removes the Cloud API connection and its stored token.
func (s *Service) DisconnectMeta(ctx context.Context, businessID uuid.UUID) error {
	if businessID == uuid.Nil {
		return apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderMetaCloud)
	if err != nil {
		return err
	}
	if conn == nil {
		return nil
	}
	return s.repository.HardDeleteConnection(ctx, conn.ID)
}

// TestMetaConnection sends a live Cloud API ping through the stored connection.
func (s *Service) TestMetaConnection(ctx context.Context, businessID uuid.UUID, recipient string) (*models.ChannelMessageDelivery, error) {
	if strings.TrimSpace(recipient) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("recipient phone number is required"))
	}
	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderMetaCloud)
	if err != nil {
		return nil, err
	}
	if conn == nil || conn.Status != models.ChannelConnectionStatusConnected {
		return nil, apperrors.Conflict(fmt.Errorf("no active meta whatsapp connection found for this business"))
	}

	return s.SendMessage(ctx, SendMessageRequest{
		ConnectionID: conn.ID,
		Recipient:    recipient,
		Text:         "Hello from Biztika! Your WhatsApp Cloud API connection is verified and working.",
	})
}

// sendMetaMessage sends through the Cloud API and records the delivery.
func (s *Service) sendMetaMessage(ctx context.Context, connection *models.ChannelConnection, req SendMessageRequest) (*models.ChannelMessageDelivery, error) {
	if s.metaClient == nil {
		return nil, apperrors.Unavailable(fmt.Errorf("meta whatsapp client is not configured"))
	}

	token := s.metaAccessToken(ctx, connection)
	if token == "" {
		_ = s.markMetaReconnect(ctx, connection, fmt.Errorf("meta access token is missing"))
		return nil, apperrors.Conflict(fmt.Errorf("meta whatsapp access token is missing; reconnect the number"))
	}
	phoneNumberID := strings.TrimSpace(connection.PhoneNumberID)
	if phoneNumberID == "" {
		return nil, apperrors.Conflict(fmt.Errorf("meta whatsapp phone_number_id is missing; reconnect the number"))
	}

	text := strings.TrimSpace(req.Text)
	caption := strings.TrimSpace(req.Caption)
	mediaURL := strings.TrimSpace(req.MediaURL)
	if text == "" && req.Interactive != nil {
		// The inbox and delivery rows show the interactive body, which is the
		// part a customer actually reads.
		text = strings.TrimSpace(req.Interactive.Body)
	}

	var (
		providerMessageID string
		err               error
	)
	switch {
	case strings.TrimSpace(req.TemplateName) != "":
		providerMessageID, err = s.metaClient.SendTemplate(
			ctx, phoneNumberID, token, req.Recipient,
			req.TemplateName, req.TemplateLanguage, req.TemplateParams,
		)
	case mediaURL != "":
		mediaType := strings.TrimSpace(req.MediaType)
		if mediaType == "" {
			mediaType = "image"
		}
		if caption == "" {
			caption = text
		}
		providerMessageID, err = s.metaClient.SendMedia(
			ctx, phoneNumberID, token, req.Recipient, mediaType, mediaURL, caption,
		)
	case req.Interactive != nil:
		providerMessageID, err = s.metaClient.SendInteractive(
			ctx, phoneNumberID, token, req.Recipient, req.Interactive,
		)
	default:
		providerMessageID, err = s.metaClient.SendText(ctx, phoneNumberID, token, req.Recipient, text)
	}

	delivery := &models.ChannelMessageDelivery{
		ConnectionID:      connection.ID,
		BusinessID:        connection.BusinessID,
		Direction:         models.ChannelMessageDirectionOutbound,
		Recipient:         meta.NormalizePhone(req.Recipient),
		Text:              text,
		MediaURL:          mediaURL,
		MediaType:         strings.TrimSpace(req.MediaType),
		Caption:           caption,
		ProviderMessageID: providerMessageID,
		MessageCategory:   normalizeWhatsAppCategory(req),
		Status:            models.ChannelMessageDeliveryStatusSent,
	}

	if err != nil {
		delivery.Status = models.ChannelMessageDeliveryStatusFailed
		delivery.LastError = err.Error()
		_ = s.repository.CreateDelivery(ctx, delivery)
		// A template send Meta refuses as not approved yet is a waiting-for-
		// review state, not a send bug. Log it clearly so the operator (and
		// the settings page) can tell the store the template is still
		// pending Meta approval. The customer gets nothing until approval;
		// the in-window free-text path is unaffected.
		if strings.TrimSpace(req.TemplateName) != "" && meta.IsTemplateNotApproved(err) {
			s.logMetaTemplateSendBlocked(connection, req.TemplateName, req.Recipient, err)
		}
		if meta.IsTokenError(err) {
			_ = s.markMetaReconnect(ctx, connection, err)
			return nil, apperrors.Conflict(fmt.Errorf("whatsapp access token expired; reconnect this number to keep sending"))
		}
		return nil, fmt.Errorf("send whatsapp message via cloud api: %w", err)
	}

	if err := s.repository.CreateDelivery(ctx, delivery); err != nil {
		return nil, fmt.Errorf("record message delivery: %w", err)
	}
	return delivery, nil
}

// ProcessMetaWebhook validates nothing itself (the handler checks the
// signature) and ingests every message and status in the batch.
func (s *Service) ProcessMetaWebhook(ctx context.Context, raw []byte) (*MetaWebhookResult, error) {
	payload, err := meta.ParsePayload(raw)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}

	result := &MetaWebhookResult{}
	for _, entry := range payload.Entry {
		for _, change := range entry.Changes {
			if change.Field != "messages" {
				continue
			}

			connection, err := s.metaConnectionFor(ctx, change.Value)
			if err != nil {
				return nil, err
			}
			if connection == nil {
				messages := len(change.Value.Messages)
				statuses := len(change.Value.Statuses)
				result.Skipped += messages + statuses
				if s.logger != nil {
					s.logger.Warn("meta webhook skipped: unknown phone_number_id",
						"phone_number_id", strings.TrimSpace(change.Value.Metadata.PhoneNumberID),
						"entry_id", entry.ID,
						"messages", messages,
						"statuses", statuses,
					)
				}
				continue
			}

			token := s.metaAccessToken(ctx, connection)
			for _, message := range change.Value.Messages {
				if err := s.handleMetaMessage(ctx, connection, token, message, raw); err != nil {
					return nil, err
				}
				result.Messages++
			}
			for _, status := range change.Value.Statuses {
				s.handleMetaStatus(ctx, connection, status)
				result.Statuses++
			}
		}
	}
	return result, nil
}

// metaConnectionFor routes a webhook to the business that owns the receiving
// phone number. When nothing is connected yet and a default business is
// configured (local testing), it provisions the connection on the spot.
func (s *Service) metaConnectionFor(ctx context.Context, value meta.Value) (*models.ChannelConnection, error) {
	phoneNumberID := strings.TrimSpace(value.Metadata.PhoneNumberID)
	if phoneNumberID == "" {
		return nil, nil
	}

	connection, err := s.repository.ByPhoneNumberID(ctx, phoneNumberID)
	if err != nil {
		return nil, err
	}
	if connection != nil {
		return connection, nil
	}

	if s.metaDefaultBusinessID == "" {
		return nil, nil
	}
	businessID, err := uuid.Parse(s.metaDefaultBusinessID)
	if err != nil || businessID == uuid.Nil {
		return nil, nil
	}

	metadata, _ := json.Marshal(map[string]any{
		"is_test_number":   true,
		"auto_provisioned": true,
	})
	connection = &models.ChannelConnection{
		ID:            uuid.New(),
		BusinessID:    businessID,
		ChannelType:   models.ChannelTypeWhatsApp,
		Provider:      ProviderMetaCloud,
		PhoneNumber:   meta.NormalizePhone(value.Metadata.DisplayPhoneNumber),
		PhoneNumberID: phoneNumberID,
		WebhookURL:    s.MetaWebhookURL(),
		DisplayName:   "WhatsApp",
		Status:        models.ChannelConnectionStatusConnected,
		Metadata:      models.JSONB(metadata),
	}
	if err := s.repository.CreateConnection(ctx, connection); err != nil {
		return nil, fmt.Errorf("provision meta whatsapp connection: %w", err)
	}
	return connection, nil
}

func (s *Service) handleMetaMessage(
	ctx context.Context,
	connection *models.ChannelConnection,
	token string,
	message meta.Message,
	raw []byte,
) error {
	providerMessageID := strings.TrimSpace(message.ID)
	if providerMessageID == "" {
		return nil
	}

	// Meta retries webhooks; a message we already stored is not processed again.
	if existing, err := s.repository.FindWebhookEventByProviderID(ctx, connection.ID, providerMessageID); err == nil && existing != nil {
		return nil
	}

	text := message.Body()
	mediaURL := ""
	mediaType := ""
	providerMediaID := ""
	mimeType := ""
	filename := ""
	caption := ""
	if mediaID, kind, caption, ok := message.MediaAttachment(); ok {
		mediaType = kind
		providerMediaID = mediaID
		if id, canonical, mediaMIME, mediaFilename, mediaCaption, metadataOK := message.MediaMetadata(); metadataOK {
			providerMediaID = id
			mediaType = canonical
			mimeType = mediaMIME
			filename = mediaFilename
			caption = mediaCaption
		}
		switch {
		case caption != "":
			text = caption
		case strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]"):
			// Placeholder body like "[image]"; the media itself is the message.
			text = ""
		}
	}

	event := &models.ChannelWebhookEvent{
		ConnectionID:      connection.ID,
		Provider:          ProviderMetaCloud,
		ProviderEventType: "message",
		ProviderMessageID: providerMessageID,
		SignatureValid:    true,
		Status:            models.ChannelWebhookEventStatusQueued,
		RawPayload:        models.JSONB(raw),
	}

	from := meta.NormalizePhone(message.From)
	delivery := &models.ChannelMessageDelivery{
		ConnectionID:      connection.ID,
		BusinessID:        connection.BusinessID,
		Direction:         models.ChannelMessageDirectionInbound,
		Recipient:         connection.PhoneNumber,
		Text:              text,
		MediaType:         mediaType,
		MediaURL:          mediaURL,
		ProviderMessageID: providerMessageID,
		Status:            models.ChannelMessageDeliveryStatusDelivered,
	}
	workPayload, _ := json.Marshal(map[string]any{
		"connection_id":       connection.ID.String(),
		"business_id":         connection.BusinessID.String(),
		"provider_message_id": providerMessageID,
		"provider_media_id":   providerMediaID,
		"provider":            ProviderMetaCloud,
		"from":                from,
		"to":                  connection.PhoneNumber,
		"text":                text,
		"media_type":          mediaType,
		"media_url":           mediaURL,
		"mime_type":           mimeType,
		"filename":            filename,
		"caption":             caption,
		"received_at":         s.now().UTC(),
	})
	inserted, err := s.repository.PersistInboundRecords(ctx, event, delivery, models.JSONB(workPayload))
	if err != nil {
		return fmt.Errorf("persist meta inbound webhook: %w", err)
	}
	if !inserted {
		return nil
	}

	inbound := &NormalizedInboundMessage{
		ConnectionID:      connection.ID,
		BusinessID:        connection.BusinessID,
		ProviderMessageID: providerMessageID,
		ProviderMediaID:   providerMediaID,
		From:              from,
		To:                connection.PhoneNumber,
		Text:              text,
		MediaType:         mediaType,
		MediaURL:          mediaURL,
		MIMEType:          mimeType,
		Filename:          filename,
		Caption:           caption,
		Direction:         "inbound",
		ReceivedAt:        s.now().UTC(),
		RawPayload:        raw,
	}

	if s.inboundHook != nil {
		if err := s.inboundHook(ctx, inbound); err != nil {
			_ = s.repository.UpdateWebhookEventStatus(ctx, connection.ID, providerMessageID, models.ChannelWebhookEventStatusFailed)
			return fmt.Errorf("process meta inbound webhook: %w", err)
		}
	}
	if completer, ok := s.repository.(interface {
		CompleteInboundWorkByProvider(context.Context, uuid.UUID, string) error
	}); ok {
		_ = completer.CompleteInboundWorkByProvider(ctx, connection.ID, providerMessageID)
	}
	if err := s.repository.UpdateWebhookEventStatus(ctx, connection.ID, providerMessageID, models.ChannelWebhookEventStatusProcessed); err != nil {
		return fmt.Errorf("mark meta inbound webhook processed: %w", err)
	}
	return nil
}

func (s *Service) handleMetaStatus(ctx context.Context, connection *models.ChannelConnection, status meta.Status) {
	messageID := strings.TrimSpace(status.ID)
	if messageID == "" {
		return
	}

	lastError := ""
	for _, item := range status.Errors {
		if message := strings.TrimSpace(item.Message); message != "" {
			lastError = message
			break
		}
		if title := strings.TrimSpace(item.Title); title != "" {
			lastError = title
			break
		}
	}

	_ = s.repository.UpdateDeliveryStatusByProviderID(
		ctx,
		connection.ID,
		messageID,
		metaDeliveryStatus(status.Status),
		lastError,
	)
	// Forward the receipt so modules that sent the message can follow it.
	if s.statusHook != nil {
		if err := s.statusHook(ctx, messageID, strings.ToLower(strings.TrimSpace(status.Status)), lastError); err != nil {
			if s.logger != nil {
				s.logger.Warn("whatsapp status hook failed", "provider_message_id", messageID, "status", status.Status, "error", err)
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(status.Status), "delivered") && s.deliveryUsageHook != nil {
		delivery, err := s.repository.DeliveryByProviderID(ctx, connection.ID, messageID)
		if err == nil && delivery != nil {
			if hookErr := s.deliveryUsageHook(ctx, delivery, s.now().UTC()); hookErr != nil && s.logger != nil {
				s.logger.Warn("whatsapp delivery billing failed", "connection_id", connection.ID, "provider_message_id", messageID, "error", hookErr)
			}
		}
	}
}

// storeMetaMedia copies inbound media into Biztika storage so the inbox keeps
// working after Meta's temporary media URL expires. Falls back to the Meta URL
// when no store is configured or the media kind can't be stored.
func (s *Service) storeMetaMedia(
	ctx context.Context,
	connection *models.ChannelConnection,
	token, mediaID, mediaType string,
) string {
	if s.metaClient == nil || token == "" || mediaID == "" {
		return ""
	}

	info, err := s.metaClient.MediaInfo(ctx, mediaID, token)
	if err != nil || info == nil || info.URL == "" {
		return ""
	}

	kind, uploadable := metaMediaKind(mediaType)
	if s.mediaStore == nil || !uploadable {
		return info.URL
	}

	data, contentType, err := s.metaClient.DownloadMedia(ctx, info.URL, token)
	if err != nil || len(data) == 0 {
		return info.URL
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = info.MimeType
	}

	publicURL, err := s.mediaStore.Upload(
		ctx,
		connection.BusinessID,
		kind,
		data,
		contentType,
		mediaExtension(contentType, info.MimeType),
	)
	if err != nil || publicURL == "" {
		return info.URL
	}
	return publicURL
}

func (s *Service) metaAccessToken(ctx context.Context, connection *models.ChannelConnection) string {
	credential, err := s.repository.GetCredential(ctx, connection.ID, models.ChannelCredentialTypeAccessToken)
	if err != nil || credential == nil {
		return ""
	}
	decrypted, err := s.decryptCredential(credential.ValueEncrypted)
	if err != nil {
		return ""
	}
	return decrypted
}

func (s *Service) storeMetaUserID(ctx context.Context, connectionID uuid.UUID, userID string) error {
	encrypted, err := s.encryptCredential(userID)
	if err != nil {
		return fmt.Errorf("encrypt meta user id: %w", err)
	}
	existing, err := s.repository.GetCredential(ctx, connectionID, models.ChannelCredentialTypeMetaUserID)
	if err != nil {
		return fmt.Errorf("load meta user credential: %w", err)
	}
	if existing != nil {
		existing.ValueEncrypted = encrypted
		existing.ExpiresAt = nil
		if err := s.repository.UpdateCredential(ctx, existing); err != nil {
			return fmt.Errorf("update meta user credential: %w", err)
		}
		return nil
	}
	cred := &models.ChannelCredential{ID: uuid.New(), ConnectionID: connectionID, CredentialType: models.ChannelCredentialTypeMetaUserID, ValueEncrypted: encrypted}
	if err := s.repository.CreateCredential(ctx, cred); err != nil {
		return fmt.Errorf("create meta user credential: %w", err)
	}
	return nil
}

func (s *Service) storeMetaToken(ctx context.Context, connectionID uuid.UUID, accessToken string) error {
	last4 := ""
	if len(accessToken) >= 4 {
		last4 = accessToken[len(accessToken)-4:]
	}

	encrypted, err := s.encryptCredential(accessToken)
	if err != nil {
		return fmt.Errorf("encrypt meta access token: %w", err)
	}

	credential, _ := s.repository.GetCredential(ctx, connectionID, models.ChannelCredentialTypeAccessToken)
	if credential != nil {
		credential.ValueEncrypted = encrypted
		credential.Last4 = last4
		if err := s.repository.UpdateCredential(ctx, credential); err != nil {
			return fmt.Errorf("update meta credential: %w", err)
		}
		return nil
	}

	if err := s.repository.CreateCredential(ctx, &models.ChannelCredential{
		ConnectionID:   connectionID,
		CredentialType: models.ChannelCredentialTypeAccessToken,
		ValueEncrypted: encrypted,
		Last4:          last4,
	}); err != nil {
		return fmt.Errorf("store meta credential: %w", err)
	}
	return nil
}

func metaMediaKind(mediaType string) (media.Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image", "sticker":
		return media.Image, true
	case "video":
		return media.Video, true
	default:
		return "", false
	}
}

func mediaExtension(contentTypes ...string) string {
	for _, contentType := range contentTypes {
		contentType = strings.TrimSpace(strings.Split(contentType, ";")[0])
		if contentType == "" {
			continue
		}
		if extensions, err := mime.ExtensionsByType(contentType); err == nil && len(extensions) > 0 {
			return extensions[0]
		}
	}
	return ".bin"
}

func metaDeliveryStatus(status string) models.ChannelMessageDeliveryStatus {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "sent":
		return models.ChannelMessageDeliveryStatusSent
	case "delivered":
		return models.ChannelMessageDeliveryStatusDelivered
	case "read":
		return models.ChannelMessageDeliveryStatusRead
	case "failed":
		return models.ChannelMessageDeliveryStatusFailed
	default:
		return models.ChannelMessageDeliveryStatusQueued
	}
}

func metaWebhookURL(baseURL string) string {
	path := "/api/v1/integrations/whatsapp/webhook/meta"
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return path
	}
	return baseURL + path
}
