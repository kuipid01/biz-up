package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/meta"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp/twilio"
	"github.com/kuipid01/bizup/internal/platform/crypto"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/media"
)

const (
	ProviderTwilio       = "twilio"
	ProviderBizUpManaged = "bizup_managed"
	ProviderMetaCloud    = "meta_cloud"
)

type InboundHook func(ctx context.Context, msg *NormalizedInboundMessage) error

type InboundWork struct {
	ID                uuid.UUID
	ConnectionID      uuid.UUID
	BusinessID        uuid.UUID
	ProviderMessageID string
	Payload           models.JSONB
	Attempts          int
	MaxAttempts       int
}

type inboundWorkRepository interface {
	ClaimInboundWork(ctx context.Context, workerID string, limit int, lease time.Duration) ([]InboundWork, error)
	CompleteInboundWork(ctx context.Context, workID uuid.UUID, workerID string) error
	RetryInboundWork(ctx context.Context, workID uuid.UUID, workerID, errMsg string, retryAfter time.Duration) error
}

type inboundWorkCompleter interface {
	CompleteInboundWorkByProvider(ctx context.Context, connectionID uuid.UUID, providerMessageID string) error
}

// StatusHook receives every provider delivery receipt (sent, delivered, read or
// failed) with the provider message id. It lets other modules, such as rider
// pings, follow the message they sent.
type StatusHook func(ctx context.Context, providerMessageID, status, failure string) error

// DeliveryUsageHook is called once a provider confirms an outbound message was
// delivered. Billing decides whether that delivery is billable.
type DeliveryUsageHook func(ctx context.Context, delivery *models.ChannelMessageDelivery, occurredAt time.Time) error

type Repository interface {
	CreateConnection(ctx context.Context, connection *models.ChannelConnection) error
	UpdateConnection(ctx context.Context, connection *models.ChannelConnection) error
	ByBusinessAndProvider(ctx context.Context, businessID uuid.UUID, provider string) (*models.ChannelConnection, error)
	ListForBusiness(ctx context.Context, businessID uuid.UUID) ([]models.ChannelConnection, error)
	ListByProvider(ctx context.Context, provider string) ([]models.ChannelConnection, error)
	ByID(ctx context.Context, connectionID uuid.UUID) (*models.ChannelConnection, error)
	ByPhoneNumber(ctx context.Context, phoneNumber string) (*models.ChannelConnection, error)
	ByPhoneNumberID(ctx context.Context, phoneNumberID string) (*models.ChannelConnection, error)
	DeleteConnection(ctx context.Context, connectionID uuid.UUID) error
	CreateCredential(ctx context.Context, credential *models.ChannelCredential) error
	UpdateCredential(ctx context.Context, credential *models.ChannelCredential) error
	GetCredential(ctx context.Context, connectionID uuid.UUID, credentialType models.ChannelCredentialType) (*models.ChannelCredential, error)
	CreateWebhookEvent(ctx context.Context, event *models.ChannelWebhookEvent) error
	PersistInboundRecords(ctx context.Context, event *models.ChannelWebhookEvent, delivery *models.ChannelMessageDelivery, workPayload models.JSONB) (bool, error)
	UpdateWebhookEventStatus(ctx context.Context, connectionID uuid.UUID, providerMessageID string, status models.ChannelWebhookEventStatus) error
	CreateDelivery(ctx context.Context, delivery *models.ChannelMessageDelivery) error
	UpdateDeliveryStatusByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string, status models.ChannelMessageDeliveryStatus, lastError string) error
	DeliveryByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string) (*models.ChannelMessageDelivery, error)
	FindWebhookEventByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string) (*models.ChannelWebhookEvent, error)
	MetaUserCredentials(ctx context.Context) ([]models.ChannelCredential, error)
	HardDeleteConnection(ctx context.Context, connectionID uuid.UUID) error
	CreateOrGetActiveMetaDeletion(ctx context.Context, req *models.MetaDataDeletionRequest) (*models.MetaDataDeletionRequest, error)
	UpdateMetaDeletionRequest(ctx context.Context, req *models.MetaDataDeletionRequest) error
	MetaDeletionRequestByCode(ctx context.Context, confirmationCode string) (*models.MetaDataDeletionRequest, error)
	MetaDeletionRequestsByHash(ctx context.Context, hash string) ([]models.MetaDataDeletionRequest, error)
	ListDueMetaDeletionRequests(ctx context.Context, now time.Time, limit, maxAttempts int) ([]models.MetaDataDeletionRequest, error)
	ClaimDueMetaDeletionRequest(ctx context.Context, id uuid.UUID, now time.Time, maxAttempts int) (*models.MetaDataDeletionRequest, error)
}

type Service struct {
	repository                 Repository
	twilioClient               *twilio.Client
	metaClient                 *meta.Client
	inboundHook                InboundHook
	statusHook                 StatusHook
	deliveryUsageHook          DeliveryUsageHook
	managedTwilioAccountSID    string
	managedTwilioAuthToken     string
	managedWhatsAppNumber      string
	metaAppID                  string
	metaAppSecret              string
	metaEmbeddedSignupConfigID string
	metaVerifyToken            string
	metaDefaultBusinessID      string
	publicBaseURL              string
	publicWebURL               string
	mediaStore                 media.Store
	encryptor                  crypto.Encryptor
	logger                     *slog.Logger
	now                        func() time.Time
}

func NewService(repository Repository) *Service {
	return &Service{
		repository:   repository,
		twilioClient: twilio.NewClient(nil),
		metaClient:   meta.NewClient(nil),
		now:          time.Now,
	}
}

func NewServiceWithTwilioClient(repository Repository, client *twilio.Client) *Service {
	return &Service{
		repository:   repository,
		twilioClient: client,
		metaClient:   meta.NewClient(nil),
		now:          time.Now,
	}
}

// NewServiceWithClients lets tests inject both provider clients.
func NewServiceWithClients(repository Repository, twilioClient *twilio.Client, metaClient *meta.Client) *Service {
	return &Service{
		repository:   repository,
		twilioClient: twilioClient,
		metaClient:   metaClient,
		now:          time.Now,
	}
}

func (s *Service) SetDeliveryUsageHook(hook DeliveryUsageHook) { s.deliveryUsageHook = hook }

func (s *Service) SetInboundHook(hook InboundHook) {
	s.inboundHook = hook
}

// StartInboundRecovery repeatedly claims persisted provider inbox work that
// has not reached downstream conversation processing. It provides crash
// recovery without making webhook acknowledgement depend on AI execution.
func (s *Service) StartInboundRecovery(ctx context.Context, interval time.Duration) {
	if s == nil || s.inboundHook == nil || interval <= 0 {
		return
	}
	repo, ok := s.repository.(inboundWorkRepository)
	if !ok {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		workerID := "inbound-" + uuid.NewString()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				works, err := repo.ClaimInboundWork(ctx, workerID, 25, 2*time.Minute)
				if err != nil {
					continue
				}
				for _, work := range works {
					var payload struct {
						ConnectionID      string `json:"connection_id"`
						BusinessID        string `json:"business_id"`
						ProviderMessageID string `json:"provider_message_id"`
						ProviderMediaID   string `json:"provider_media_id"`
						Provider          string `json:"provider"`
						From              string `json:"from"`
						To                string `json:"to"`
						Text              string `json:"text"`
						MediaType         string `json:"media_type"`
						MediaURL          string `json:"media_url"`
						MIMEType          string `json:"mime_type"`
						Filename          string `json:"filename"`
						Caption           string `json:"caption"`
					}
					if err := json.Unmarshal(work.Payload, &payload); err != nil {
						_ = repo.RetryInboundWork(ctx, work.ID, workerID, err.Error(), time.Minute)
						continue
					}
					businessID, err := uuid.Parse(payload.BusinessID)
					if err != nil {
						businessID = work.BusinessID
					}
					connectionID, err := uuid.Parse(payload.ConnectionID)
					if err != nil {
						connectionID = work.ConnectionID
					}
					message := &NormalizedInboundMessage{
						ConnectionID:      connectionID,
						BusinessID:        businessID,
						ProviderMessageID: payload.ProviderMessageID,
						ProviderMediaID:   payload.ProviderMediaID,
						From:              payload.From,
						To:                payload.To,
						Text:              payload.Text,
						MediaType:         payload.MediaType,
						MediaURL:          payload.MediaURL,
						MIMEType:          payload.MIMEType,
						Filename:          payload.Filename,
						Caption:           payload.Caption,
						Direction:         "inbound",
						ReceivedAt:        time.Now().UTC(),
					}
					if err := s.inboundHook(ctx, message); err != nil {
						if work.Attempts >= work.MaxAttempts {
							_ = repo.RetryInboundWork(ctx, work.ID, workerID, err.Error(), time.Hour)
						} else {
							_ = repo.RetryInboundWork(ctx, work.ID, workerID, err.Error(), retryInboundBackoff(work.Attempts))
						}
						continue
					}
					if err := repo.CompleteInboundWork(ctx, work.ID, workerID); err == nil {
						_ = s.repository.UpdateWebhookEventStatus(ctx, work.ConnectionID, work.ProviderMessageID, models.ChannelWebhookEventStatusProcessed)
					}
				}
			}
		}
	}()
}

func retryInboundBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 5 {
		attempt = 5
	}
	return time.Duration(1<<attempt) * time.Second
}

// SetStatusHook installs the receipt listener used by rider pings.
func (s *Service) SetStatusHook(hook StatusHook) {
	s.statusHook = hook
}

func (s *Service) SetEncryptor(enc crypto.Encryptor) {
	s.encryptor = enc
}

// SetLogger installs the structured logger used for operational diagnostics.
// It never receives credentials or decrypted tokens.
func (s *Service) SetLogger(logger *slog.Logger) {
	s.logger = logger
}

// encryptCredential encrypts a credential before it is persisted. A missing
// encryptor is an error rather than a silent plaintext write, so a
// misconfigured deployment can never store merchant tokens in clear text.
func (s *Service) encryptCredential(plaintext string) (string, error) {
	if s.encryptor == nil {
		return "", fmt.Errorf("credential encryptor is not configured")
	}
	return s.encryptor.Encrypt(plaintext)
}

// decryptCredential decrypts a stored credential. Legacy plaintext values are
// returned unchanged by the encryptor so pre-encryption connections keep
// working until the startup migration rewrites them.
func (s *Service) decryptCredential(ciphertext string) (string, error) {
	if s.encryptor == nil {
		return "", fmt.Errorf("credential encryptor is not configured")
	}
	return s.encryptor.Decrypt(ciphertext)
}

func (s *Service) SetManagedConfig(accountSID, authToken, whatsappNumber string) {
	s.managedTwilioAccountSID = strings.TrimSpace(accountSID)
	s.managedTwilioAuthToken = strings.TrimSpace(authToken)
	s.managedWhatsAppNumber = strings.TrimSpace(whatsappNumber)
}

// ConnectTwilio verifies merchant Twilio credentials with Twilio and saves the connection.
func (s *Service) ConnectTwilio(ctx context.Context, req ConnectTwilioRequest) (*ConnectTwilioResponse, error) {
	if req.BusinessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	accountSID := strings.TrimSpace(req.AccountSID)
	authToken := strings.TrimSpace(req.AuthToken)
	phoneNumber := strings.TrimSpace(req.PhoneNumber)

	if accountSID == "" {
		return nil, apperrors.Invalid(fmt.Errorf("account_sid is required"))
	}
	if !strings.HasPrefix(accountSID, "AC") {
		return nil, apperrors.Invalid(fmt.Errorf("invalid account_sid: must begin with 'AC'"))
	}
	if authToken == "" {
		return nil, apperrors.Invalid(fmt.Errorf("auth_token is required"))
	}
	if phoneNumber == "" {
		return nil, apperrors.Invalid(fmt.Errorf("phone_number is required"))
	}

	// Step 1: Live verification of credentials with Twilio API
	_, err := s.twilioClient.VerifyCredentials(ctx, accountSID, authToken)
	if err != nil {
		return nil, apperrors.Invalid(fmt.Errorf("could not verify twilio credentials: %w", err))
	}

	cleanNumber := twilio.CleanWhatsAppNumber(phoneNumber)
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = "WhatsApp (" + cleanNumber + ")"
	}

	connectionID := uuid.New()
	webhookBase := strings.TrimRight(strings.TrimSpace(req.WebhookBaseURL), "/")
	if webhookBase == "" {
		webhookBase = "/api/v1/integrations/whatsapp/webhook"
	} else {
		webhookBase = webhookBase + "/api/v1/integrations/whatsapp/webhook"
	}
	webhookURL := fmt.Sprintf("%s/%s", webhookBase, connectionID.String())

	metaMap := req.Metadata
	if metaMap == nil {
		metaMap = make(map[string]any)
	}
	metaMap["is_sandbox"] = req.IsSandbox
	metadataBytes, _ := json.Marshal(metaMap)

	// Step 2: Check if existing connection exists for this business
	existingConn, _ := s.repository.ByBusinessAndProvider(ctx, req.BusinessID, ProviderTwilio)
	var conn *models.ChannelConnection

	if existingConn != nil {
		conn = existingConn
		conn.PhoneNumber = cleanNumber
		conn.BusinessAccountID = accountSID
		conn.DisplayName = displayName
		conn.WebhookURL = webhookURL
		conn.Status = models.ChannelConnectionStatusConnected
		conn.Metadata = models.JSONB(metadataBytes)
		if err := s.repository.UpdateConnection(ctx, conn); err != nil {
			return nil, fmt.Errorf("update connection: %w", err)
		}
		connectionID = conn.ID
	} else {
		conn = &models.ChannelConnection{
			ID:                connectionID,
			BusinessID:        req.BusinessID,
			ChannelType:       models.ChannelTypeWhatsApp,
			Provider:          ProviderTwilio,
			PhoneNumber:       cleanNumber,
			BusinessAccountID: accountSID,
			WebhookURL:        webhookURL,
			DisplayName:       displayName,
			Status:            models.ChannelConnectionStatusConnected,
			Metadata:          models.JSONB(metadataBytes),
		}
		if err := s.repository.CreateConnection(ctx, conn); err != nil {
			return nil, fmt.Errorf("create connection: %w", err)
		}
	}

	// Step 3: Save credentials
	last4 := ""
	if len(authToken) >= 4 {
		last4 = authToken[len(authToken)-4:]
	}

	encryptedToken, err := s.encryptCredential(authToken)
	if err != nil {
		return nil, fmt.Errorf("encrypt twilio credential: %w", err)
	}

	cred, _ := s.repository.GetCredential(ctx, conn.ID, models.ChannelCredentialTypeAPIKey)
	if cred != nil {
		cred.ValueEncrypted = encryptedToken
		cred.Last4 = last4
		if err := s.repository.UpdateCredential(ctx, cred); err != nil {
			return nil, fmt.Errorf("update twilio credential: %w", err)
		}
	} else {
		if err := s.repository.CreateCredential(ctx, &models.ChannelCredential{
			ConnectionID:   conn.ID,
			CredentialType: models.ChannelCredentialTypeAPIKey,
			ValueEncrypted: encryptedToken,
			Last4:          last4,
		}); err != nil {
			return nil, fmt.Errorf("store twilio credential: %w", err)
		}
	}

	setupGuide := fmt.Sprintf(
		"Paste this Webhook URL into your Twilio Console under WhatsApp Sender settings for %s:\n%s",
		cleanNumber,
		webhookURL,
	)

	return &ConnectTwilioResponse{
		ConnectionID: conn.ID,
		BusinessID:   conn.BusinessID,
		Provider:     conn.Provider,
		PhoneNumber:  conn.PhoneNumber,
		AccountSID:   conn.BusinessAccountID,
		WebhookURL:   conn.WebhookURL,
		Status:       string(conn.Status),
		IsSandbox:    req.IsSandbox,
		SetupGuide:   setupGuide,
	}, nil
}

// ResolveInboundMedia downloads provider media asynchronously, validates its
// MIME and size, and permanently stores it through the existing media store.
// It returns the stable storage URL and actual MIME type for the assistant.
func (s *Service) ResolveInboundMedia(ctx context.Context, connectionID uuid.UUID, providerMediaID, mediaKind, mediaURL, declaredMIME string) (string, string, error) {
	if s.mediaStore == nil {
		return "", "", fmt.Errorf("media storage is not configured")
	}
	connection, err := s.repository.ByID(ctx, connectionID)
	if err != nil || connection == nil {
		return "", "", fmt.Errorf("load media connection")
	}
	var data []byte
	var mime = strings.TrimSpace(declaredMIME)
	if connection.Provider == ProviderMetaCloud {
		token := s.metaAccessToken(ctx, connection)
		if token == "" {
			return "", "", fmt.Errorf("Meta media credentials are not configured")
		}
		info, err := s.metaClient.MediaInfo(ctx, providerMediaID, token)
		if err != nil || info == nil {
			return "", "", fmt.Errorf("resolve Meta media: %w", err)
		}
		data, mime, err = s.metaClient.DownloadMedia(ctx, info.URL, token)
		if err != nil {
			return "", "", err
		}
		if strings.TrimSpace(mime) == "" {
			mime = strings.TrimSpace(info.MimeType)
		}
	} else if connection.Provider == ProviderTwilio || connection.Provider == ProviderBizUpManaged {
		accountSID := connection.BusinessAccountID
		authToken := ""
		if connection.Provider == ProviderBizUpManaged {
			authToken = s.managedTwilioAuthToken
		} else {
			cred, err := s.repository.GetCredential(ctx, connection.ID, models.ChannelCredentialTypeAPIKey)
			if err != nil || cred == nil {
				return "", "", fmt.Errorf("Twilio media credentials are not configured")
			}
			authToken, err = s.decryptCredential(cred.ValueEncrypted)
			if err != nil {
				return "", "", fmt.Errorf("decrypt Twilio media credentials")
			}
		}
		data, mime, err = s.twilioClient.DownloadMedia(ctx, accountSID, authToken, mediaURL)
		if err != nil {
			return "", "", err
		}
	} else {
		return "", "", fmt.Errorf("unsupported media provider")
	}
	if len(data) == 0 {
		return "", "", fmt.Errorf("media download is empty")
	}
	if len(data) > 25<<20 {
		return "", "", fmt.Errorf("media exceeds 25 MB limit")
	}
	canonical := canonicalMediaKind(mime)
	if canonical == "" {
		canonical = canonicalMediaKind(mediaKind)
	}
	if canonical == "video" || canonical == "document" || canonical == "sticker" {
		kind := media.Document
		if canonical == "video" {
			kind = media.Video
		} else if canonical == "sticker" {
			kind = media.Sticker
		}
		publicURL, err := s.mediaStore.Upload(ctx, connection.BusinessID, kind, data, mime, mediaExtension(mime))
		if err != nil {
			return "", "", err
		}
		return publicURL, mime, nil
	}
	if canonical != "audio" && canonical != "image" {
		return "", "", fmt.Errorf("unsupported media type %q", canonical)
	}
	kind := media.Image
	if canonical == "audio" {
		kind = media.Audio
	}
	publicURL, err := s.mediaStore.Upload(ctx, connection.BusinessID, kind, data, mime, mediaExtension(mime))
	if err != nil {
		return "", "", err
	}
	return publicURL, mime, nil
}

// GetTwilioStatus returns the current business Twilio WhatsApp connection status.
func (s *Service) GetTwilioStatus(ctx context.Context, businessID uuid.UUID) (*TwilioStatusResponse, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}

	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderTwilio)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return &TwilioStatusResponse{IsConnected: false}, nil
	}

	var metaMap map[string]any
	_ = json.Unmarshal([]byte(conn.Metadata), &metaMap)
	isSandbox, _ := metaMap["is_sandbox"].(bool)

	return &TwilioStatusResponse{
		IsConnected:  conn.Status == models.ChannelConnectionStatusConnected,
		ConnectionID: &conn.ID,
		PhoneNumber:  conn.PhoneNumber,
		AccountSID:   conn.BusinessAccountID,
		WebhookURL:   conn.WebhookURL,
		Status:       string(conn.Status),
		IsSandbox:    isSandbox,
		CreatedAt:    &conn.CreatedAt,
		UpdatedAt:    &conn.UpdatedAt,
	}, nil
}

// TestTwilioConnection sends a live test WhatsApp ping to verify outbound messaging.
func (s *Service) TestTwilioConnection(ctx context.Context, businessID uuid.UUID, recipient string) (*models.ChannelMessageDelivery, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	if strings.TrimSpace(recipient) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("recipient phone number is required"))
	}

	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderTwilio)
	if err != nil {
		return nil, err
	}
	if conn == nil || conn.Status != models.ChannelConnectionStatusConnected {
		return nil, apperrors.Conflict(fmt.Errorf("no active twilio whatsapp connection found for this business"))
	}

	return s.SendMessage(ctx, SendMessageRequest{
		ConnectionID: conn.ID,
		Recipient:    recipient,
		Text:         "Hello from Biztika! Your Twilio WhatsApp integration is verified and working.",
	})
}

// DisconnectTwilio removes the business's Twilio connection.
func (s *Service) DisconnectTwilio(ctx context.Context, businessID uuid.UUID) error {
	if businessID == uuid.Nil {
		return apperrors.Invalid(fmt.Errorf("business_id is required"))
	}

	conn, err := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderTwilio)
	if err != nil {
		return err
	}
	if conn == nil {
		return nil
	}

	return s.repository.HardDeleteConnection(ctx, conn.ID)
}

func extractBusinessRef(text string) (uuid.UUID, bool) {
	lower := strings.ToLower(text)
	idx := strings.Index(lower, "ref:")
	if idx == -1 {
		return uuid.Nil, false
	}
	sub := text[idx+4:]
	sub = strings.TrimPrefix(sub, "b_")
	end := strings.IndexAny(sub, "] ,;\n\r\t")
	var rawID string
	if end != -1 {
		rawID = sub[:end]
	} else {
		rawID = sub
	}
	parsed, err := uuid.Parse(strings.TrimSpace(rawID))
	if err == nil && parsed != uuid.Nil {
		return parsed, true
	}
	return uuid.Nil, false
}

// ProvisionManagedNumber assigns/activates a Biztika-managed WhatsApp number for the business (Option 2).
func (s *Service) ProvisionManagedNumber(ctx context.Context, businessID uuid.UUID, displayName string) (*ProvisionManagedResponse, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}

	phone := s.managedWhatsAppNumber
	if phone == "" {
		phone = "+2348000BIZTIKA"
	}

	cleanNumber := twilio.CleanWhatsAppNumber(phone)
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = "Biztika Store"
	}

	welcomeText := fmt.Sprintf("Hi, I want to order from %s [ref:%s]", name, businessID.String())
	linkDigits := strings.TrimPrefix(cleanNumber, "+")
	storeLink := fmt.Sprintf("https://wa.me/%s?text=%s", linkDigits, url.QueryEscape(welcomeText))
	qrCodeURL := fmt.Sprintf("https://api.qrserver.com/v1/create-qr-code/?size=300x300&data=%s", url.QueryEscape(storeLink))

	metaMap := map[string]any{
		"is_managed":  true,
		"store_link":  storeLink,
		"qr_code_url": qrCodeURL,
	}
	metaBytes, _ := json.Marshal(metaMap)

	existingConn, _ := s.repository.ByBusinessAndProvider(ctx, businessID, ProviderBizUpManaged)
	var conn *models.ChannelConnection

	if existingConn != nil {
		conn = existingConn
		conn.PhoneNumber = cleanNumber
		conn.DisplayName = name
		conn.Status = models.ChannelConnectionStatusConnected
		conn.Metadata = models.JSONB(metaBytes)
		if err := s.repository.UpdateConnection(ctx, conn); err != nil {
			return nil, fmt.Errorf("update managed connection: %w", err)
		}
	} else {
		conn = &models.ChannelConnection{
			ID:          uuid.New(),
			BusinessID:  businessID,
			ChannelType: models.ChannelTypeWhatsApp,
			Provider:    ProviderBizUpManaged,
			PhoneNumber: cleanNumber,
			DisplayName: name,
			Status:      models.ChannelConnectionStatusConnected,
			Metadata:    models.JSONB(metaBytes),
		}
		if err := s.repository.CreateConnection(ctx, conn); err != nil {
			return nil, fmt.Errorf("create managed connection: %w", err)
		}
	}

	return &ProvisionManagedResponse{
		ConnectionID: conn.ID,
		BusinessID:   conn.BusinessID,
		Provider:     conn.Provider,
		PhoneNumber:  conn.PhoneNumber,
		StoreLink:    storeLink,
		QRCodeURL:    qrCodeURL,
		Status:       string(conn.Status),
	}, nil
}

// SendMessage sends an outbound WhatsApp text or media message through Twilio or Biztika Managed.
func normalizeWhatsAppCategory(req SendMessageRequest) string {
	category := strings.ToLower(strings.TrimSpace(req.MessageCategory))
	switch category {
	case "marketing", "utility", "authentication", "service":
		return category
	}
	if strings.TrimSpace(req.TemplateName) != "" {
		return "utility"
	}
	return "service"
}

func (s *Service) SendMessage(ctx context.Context, req SendMessageRequest) (*models.ChannelMessageDelivery, error) {
	if req.ConnectionID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("connection_id is required"))
	}
	if strings.TrimSpace(req.Recipient) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("recipient is required"))
	}
	if strings.TrimSpace(req.Text) == "" &&
		strings.TrimSpace(req.MediaURL) == "" &&
		strings.TrimSpace(req.TemplateName) == "" &&
		req.Interactive == nil {
		return nil, apperrors.Invalid(fmt.Errorf("text, media_url, template_name or interactive is required"))
	}

	connection, err := s.repository.ByID(ctx, req.ConnectionID)
	if err != nil {
		return nil, err
	}
	if connection == nil {
		return nil, apperrors.NotFound(fmt.Errorf("connection not found"))
	}
	if connection.Status != models.ChannelConnectionStatusConnected {
		return nil, apperrors.Conflict(fmt.Errorf("whatsapp connection is not active"))
	}

	if connection.Provider == ProviderMetaCloud {
		return s.sendMetaMessage(ctx, connection, req)
	}

	var accountSID, authToken string
	if connection.Provider == ProviderBizUpManaged {
		accountSID = s.managedTwilioAccountSID
		authToken = s.managedTwilioAuthToken
	} else {
		credential, err := s.repository.GetCredential(ctx, req.ConnectionID, models.ChannelCredentialTypeAPIKey)
		if err != nil {
			return nil, fmt.Errorf("retrieve twilio credential: %w", err)
		}
		accountSID = connection.BusinessAccountID
		decryptedToken, err := s.decryptCredential(credential.ValueEncrypted)
		if err != nil {
			return nil, fmt.Errorf("decrypt twilio credential: %w", err)
		}
		authToken = decryptedToken
	}

	body := strings.TrimSpace(req.Text)
	if body == "" {
		body = strings.TrimSpace(req.Caption)
	}

	providerMessageID := ""
	if accountSID != "" && authToken != "" && s.twilioClient != nil {
		twilioResp, err := s.twilioClient.SendWhatsAppMessage(ctx, twilio.SendMessageInput{
			AccountSID: accountSID,
			AuthToken:  authToken,
			From:       connection.PhoneNumber,
			To:         req.Recipient,
			Body:       body,
			MediaURL:   strings.TrimSpace(req.MediaURL),
		})
		if err != nil {
			return nil, fmt.Errorf("send message via twilio: %w", err)
		}
		providerMessageID = twilioResp.SID
	} else {
		// Generated message ID for managed simulator / dev mode
		providerMessageID = fmt.Sprintf("SM%s", strings.ReplaceAll(uuid.New().String(), "-", "")[:24])
	}

	delivery := &models.ChannelMessageDelivery{
		ConnectionID:      connection.ID,
		BusinessID:        connection.BusinessID,
		Direction:         models.ChannelMessageDirectionOutbound,
		Recipient:         twilio.CleanWhatsAppNumber(req.Recipient),
		Text:              body,
		MediaURL:          strings.TrimSpace(req.MediaURL),
		Caption:           strings.TrimSpace(req.Caption),
		ProviderMessageID: providerMessageID,
		MessageCategory:   normalizeWhatsAppCategory(req),
		Status:            models.ChannelMessageDeliveryStatusSent,
	}

	if err := s.repository.CreateDelivery(ctx, delivery); err != nil {
		return nil, fmt.Errorf("record message delivery: %w", err)
	}

	return delivery, nil
}

// canonicalMediaKind maps MIME types and provider labels into canonical message
// kinds. Unknown types remain unsupported instead of being mislabelled.
func canonicalMediaKind(value string) string {
	mime := strings.ToLower(strings.TrimSpace(strings.Split(value, ";")[0]))
	switch {
	case strings.HasPrefix(mime, "image/"):
		if strings.Contains(mime, "sticker") {
			return "sticker"
		}
		return "image"
	case strings.HasPrefix(mime, "audio/"), strings.HasPrefix(mime, "voice/"):
		return "audio"
	case strings.HasPrefix(mime, "video/"):
		return "video"
	case mime == "application/pdf",
		strings.HasPrefix(mime, "application/msword"),
		strings.HasPrefix(mime, "application/vnd."),
		strings.HasPrefix(mime, "text/"):
		return "document"
	default:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "image", "audio", "video", "document", "sticker":
			return strings.ToLower(strings.TrimSpace(value))
		}
		return ""
	}
}

// ProcessTwilioWebhook verifies and processes an incoming Twilio WhatsApp message.
func (s *Service) ProcessTwilioWebhook(
	ctx context.Context,
	connectionID uuid.UUID,
	fullURL string,
	formData map[string]string,
	signature string,
) (*NormalizedInboundMessage, error) {
	var connection *models.ChannelConnection
	if connectionID != uuid.Nil {
		var err error
		connection, err = s.repository.ByID(ctx, connectionID)
		if err != nil {
			return nil, err
		}
	} else {
		// 1. Check if the message contains an explicit business ref (e.g. from wa.me link)
		if refID, ok := extractBusinessRef(formData["Body"]); ok {
			conn, err := s.repository.ByBusinessAndProvider(ctx, refID, ProviderBizUpManaged)
			if err == nil && conn != nil {
				connection = conn
			}
		}

		// 2. Fall back to matching by destination phone number
		if connection == nil {
			toNum := twilio.CleanWhatsAppNumber(formData["To"])
			if toNum != "" {
				var err error
				connection, err = s.repository.ByPhoneNumber(ctx, toNum)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	if connection == nil {
		return nil, apperrors.NotFound(fmt.Errorf("connection not found"))
	}

	// Twilio webhooks always fail closed. Missing signatures or unconfigured
	// credentials must never be accepted.
	secret := ""
	if connection.Provider == ProviderBizUpManaged {
		secret = strings.TrimSpace(s.managedTwilioAuthToken)
	} else {
		cred, err := s.repository.GetCredential(ctx, connection.ID, models.ChannelCredentialTypeAPIKey)
		if err != nil {
			return nil, apperrors.Unavailable(fmt.Errorf("load Twilio webhook credentials: %w", err))
		}
		if cred == nil {
			return nil, apperrors.Forbidden(fmt.Errorf("Twilio webhook secret is not configured"))
		}
		dec, decErr := s.decryptCredential(cred.ValueEncrypted)
		if decErr != nil {
			return nil, apperrors.Forbidden(fmt.Errorf("Twilio webhook secret could not be decrypted"))
		}
		secret = strings.TrimSpace(dec)
	}
	if secret == "" {
		return nil, apperrors.Forbidden(fmt.Errorf("Twilio webhook secret is not configured"))
	}
	if strings.TrimSpace(signature) == "" || !twilio.ValidateSignature(fullURL, formData, signature, secret) {
		return nil, apperrors.Invalid(fmt.Errorf("invalid twilio webhook signature"))
	}

	providerMessageID := formData["MessageSid"]
	if providerMessageID == "" {
		providerMessageID = formData["SmsSid"]
	}
	if providerMessageID == "" {
		return nil, apperrors.Invalid(fmt.Errorf("webhook payload missing MessageSid"))
	}

	// Deduplication
	existing, err := s.repository.FindWebhookEventByProviderID(ctx, connection.ID, providerMessageID)
	if err == nil && existing != nil {
		return nil, nil // Already processed
	}

	rawPayload, _ := json.Marshal(formData)
	event := &models.ChannelWebhookEvent{
		ConnectionID:      connection.ID,
		Provider:          connection.Provider,
		ProviderEventType: "incoming_message",
		ProviderMessageID: providerMessageID,
		SignatureValid:    true,
		Status:            models.ChannelWebhookEventStatusQueued,
		RawPayload:        models.JSONB(rawPayload),
	}

	fromNum := twilio.CleanWhatsAppNumber(formData["From"])
	toNum := twilio.CleanWhatsAppNumber(formData["To"])
	text := formData["Body"]
	mediaURL := formData["MediaUrl0"]
	mediaType := formData["MediaContentType0"]
	canonicalMediaType := canonicalMediaKind(mediaType)

	delivery := &models.ChannelMessageDelivery{
		ConnectionID:      connection.ID,
		BusinessID:        connection.BusinessID,
		Direction:         models.ChannelMessageDirectionInbound,
		Recipient:         toNum,
		Text:              text,
		MediaURL:          mediaURL,
		MediaType:         canonicalMediaType,
		ProviderMessageID: providerMessageID,
		Status:            models.ChannelMessageDeliveryStatusDelivered,
	}
	workPayload, _ := json.Marshal(map[string]any{
		"connection_id":       connection.ID.String(),
		"business_id":         connection.BusinessID.String(),
		"provider_message_id": providerMessageID,
		"provider":            string(connection.Provider),
		"from":                fromNum,
		"to":                  toNum,
		"text":                text,
		"media_type":          canonicalMediaType,
		"media_url":           mediaURL,
		"mime_type":           mediaType,
		"received_at":         s.now().UTC(),
	})
	inserted, err := s.repository.PersistInboundRecords(ctx, event, delivery, models.JSONB(workPayload))
	if err != nil {
		return nil, fmt.Errorf("persist inbound webhook: %w", err)
	}
	if !inserted {
		return nil, nil
	}

	inboundMsg := &NormalizedInboundMessage{
		ConnectionID:      connection.ID,
		BusinessID:        connection.BusinessID,
		ProviderMessageID: providerMessageID,
		From:              fromNum,
		To:                toNum,
		Text:              text,
		ProviderMediaID:   mediaURL,
		MediaType:         canonicalMediaType,
		MediaURL:          mediaURL,
		MIMEType:          mediaType,
		Direction:         "inbound",
		ReceivedAt:        s.now().UTC(),
		RawPayload:        rawPayload,
	}

	if s.inboundHook != nil {
		if err := s.inboundHook(ctx, inboundMsg); err != nil {
			_ = s.repository.UpdateWebhookEventStatus(ctx, connection.ID, providerMessageID, models.ChannelWebhookEventStatusFailed)
			return nil, fmt.Errorf("process inbound webhook: %w", err)
		}
	}
	if completer, ok := s.repository.(inboundWorkCompleter); ok {
		_ = completer.CompleteInboundWorkByProvider(ctx, connection.ID, providerMessageID)
	}
	if err := s.repository.UpdateWebhookEventStatus(ctx, connection.ID, providerMessageID, models.ChannelWebhookEventStatusProcessed); err != nil {
		return nil, fmt.Errorf("mark inbound webhook processed: %w", err)
	}

	return inboundMsg, nil
}

// Status returns WhatsApp connections for a business.
func (s *Service) Status(ctx context.Context, businessID uuid.UUID) ([]models.ChannelConnection, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	return s.repository.ListForBusiness(ctx, businessID)
}

// DeleteConnection removes a WhatsApp connection.
func (s *Service) DeleteConnection(ctx context.Context, businessID, connectionID uuid.UUID) error {
	if businessID == uuid.Nil || connectionID == uuid.Nil {
		return apperrors.Invalid(fmt.Errorf("business_id and connection_id are required"))
	}
	connection, err := s.repository.ByID(ctx, connectionID)
	if err != nil {
		return err
	}
	if connection == nil {
		return apperrors.NotFound(fmt.Errorf("connection not found"))
	}
	if connection.BusinessID != businessID {
		return apperrors.Forbidden(fmt.Errorf("connection does not belong to this business"))
	}
	return s.repository.HardDeleteConnection(ctx, connectionID)
}

// --- GORM Repository Implementation ---

type GormRepository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *GormRepository {
	return &GormRepository{db: db}
}

func (r *GormRepository) CreateConnection(ctx context.Context, connection *models.ChannelConnection) error {
	if err := r.db.WithContext(ctx).Create(connection).Error; err != nil {
		return fmt.Errorf("create channel connection: %w", err)
	}
	return nil
}

func (r *GormRepository) UpdateConnection(ctx context.Context, connection *models.ChannelConnection) error {
	if err := r.db.WithContext(ctx).Save(connection).Error; err != nil {
		return fmt.Errorf("update channel connection: %w", err)
	}
	return nil
}

func (r *GormRepository) ByBusinessAndProvider(ctx context.Context, businessID uuid.UUID, provider string) (*models.ChannelConnection, error) {
	var connection models.ChannelConnection
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND provider = ?", businessID, provider).
		First(&connection).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load connection: %w", err)
	}
	return &connection, nil
}

func (r *GormRepository) ListForBusiness(ctx context.Context, businessID uuid.UUID) ([]models.ChannelConnection, error) {
	var connections []models.ChannelConnection
	err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Order("created_at DESC").
		Find(&connections).Error
	if err != nil {
		return nil, fmt.Errorf("list connections: %w", err)
	}
	return connections, nil
}

func (r *GormRepository) ListByProvider(ctx context.Context, provider string) ([]models.ChannelConnection, error) {
	var connections []models.ChannelConnection
	err := r.db.WithContext(ctx).
		Where("provider = ?", provider).
		Find(&connections).Error
	if err != nil {
		return nil, fmt.Errorf("list connections by provider: %w", err)
	}
	return connections, nil
}

func (r *GormRepository) ByID(ctx context.Context, connectionID uuid.UUID) (*models.ChannelConnection, error) {
	var connection models.ChannelConnection
	err := r.db.WithContext(ctx).First(&connection, "id = ?", connectionID).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load connection: %w", err)
	}
	return &connection, nil
}

func (r *GormRepository) ByPhoneNumber(ctx context.Context, phoneNumber string) (*models.ChannelConnection, error) {
	var connection models.ChannelConnection
	clean := strings.TrimPrefix(strings.TrimSpace(phoneNumber), "+")
	withPlus := "+" + clean
	err := r.db.WithContext(ctx).
		Where("(phone_number = ? OR phone_number = ? OR phone_number = ?) AND status = ?", phoneNumber, clean, withPlus, models.ChannelConnectionStatusConnected).
		First(&connection).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load connection by phone: %w", err)
	}
	return &connection, nil
}

func (r *GormRepository) DeleteConnection(ctx context.Context, connectionID uuid.UUID) error {
	result := r.db.WithContext(ctx).Delete(&models.ChannelConnection{}, "id = ?", connectionID)
	if result.Error != nil {
		return fmt.Errorf("delete connection: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("connection not found"))
	}
	return nil
}

func (r *GormRepository) CreateCredential(ctx context.Context, credential *models.ChannelCredential) error {
	if err := r.db.WithContext(ctx).Create(credential).Error; err != nil {
		return fmt.Errorf("create credential: %w", err)
	}
	return nil
}

func (r *GormRepository) UpdateCredential(ctx context.Context, credential *models.ChannelCredential) error {
	if err := r.db.WithContext(ctx).Save(credential).Error; err != nil {
		return fmt.Errorf("update credential: %w", err)
	}
	return nil
}

func (r *GormRepository) GetCredential(ctx context.Context, connectionID uuid.UUID, credentialType models.ChannelCredentialType) (*models.ChannelCredential, error) {
	var credential models.ChannelCredential
	err := r.db.WithContext(ctx).
		Where("connection_id = ? AND credential_type = ?", connectionID, credentialType).
		First(&credential).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("credential not found"))
		}
		return nil, fmt.Errorf("load credential: %w", err)
	}
	return &credential, nil
}

func (r *GormRepository) CreateWebhookEvent(ctx context.Context, event *models.ChannelWebhookEvent) error {
	if err := r.db.WithContext(ctx).Create(event).Error; err != nil {
		return fmt.Errorf("create webhook event: %w", err)
	}
	return nil
}

func (r *GormRepository) PersistInboundRecords(ctx context.Context, event *models.ChannelWebhookEvent, delivery *models.ChannelMessageDelivery, workPayload models.JSONB) (bool, error) {
	inserted := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if event.ID == uuid.Nil {
			event.ID = uuid.New()
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(event)
		if result.Error != nil {
			return fmt.Errorf("create inbound webhook event: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		inserted = true
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(delivery).Error; err != nil {
			return fmt.Errorf("create inbound delivery: %w", err)
		}
		if len(workPayload) == 0 {
			workPayload = models.JSONB(`{}`)
		}
		work := map[string]any{
			"id":                  uuid.New(),
			"webhook_event_id":    event.ID,
			"connection_id":       event.ConnectionID,
			"business_id":         delivery.BusinessID,
			"provider_message_id": event.ProviderMessageID,
			"status":              "pending",
			"payload":             workPayload,
			"attempts":            0,
			"max_attempts":        10,
			"next_attempt_at":     time.Now().UTC(),
			"locked_by":           "",
			"created_at":          time.Now().UTC(),
			"updated_at":          time.Now().UTC(),
		}
		if err := tx.Table("inbound_work_items").Create(&work).Error; err != nil {
			return fmt.Errorf("create inbound work item: %w", err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return inserted, nil
}

func (r *GormRepository) UpdateWebhookEventStatus(ctx context.Context, connectionID uuid.UUID, providerMessageID string, status models.ChannelWebhookEventStatus) error {
	result := r.db.WithContext(ctx).Model(&models.ChannelWebhookEvent{}).
		Where("connection_id = ? AND provider_message_id = ?", connectionID, providerMessageID).
		Updates(map[string]any{"status": status, "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return fmt.Errorf("update webhook event status: %w", result.Error)
	}
	return nil
}

func (r *GormRepository) ClaimInboundWork(ctx context.Context, workerID string, limit int, lease time.Duration) ([]InboundWork, error) {
	if limit <= 0 {
		limit = 25
	}
	now := time.Now().UTC()
	leaseUntil := now.Add(lease)
	var works []InboundWork
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []struct {
			ID                uuid.UUID    `gorm:"column:id"`
			ConnectionID      uuid.UUID    `gorm:"column:connection_id"`
			BusinessID        uuid.UUID    `gorm:"column:business_id"`
			ProviderMessageID string       `gorm:"column:provider_message_id"`
			Payload           models.JSONB `gorm:"column:payload"`
			Attempts          int          `gorm:"column:attempts"`
			MaxAttempts       int          `gorm:"column:max_attempts"`
		}
		if err := tx.Raw(
			`WITH candidates AS (
			   SELECT id FROM inbound_work_items
			    WHERE (status IN ('pending','retry_wait') AND next_attempt_at <= ?)
			       OR (status = 'processing' AND (lease_expires_at IS NULL OR lease_expires_at < ?))
			    ORDER BY created_at ASC
			    FOR UPDATE SKIP LOCKED
			    LIMIT ?
			 )
			 UPDATE inbound_work_items w
			    SET status='processing', attempts=attempts+1, locked_by=?,
			        lease_expires_at=?, updated_at=?
			   FROM candidates c
			  WHERE w.id=c.id
			RETURNING w.id, w.connection_id, w.business_id, w.provider_message_id,
			          w.payload, w.attempts, w.max_attempts`,
			now, now, limit, workerID, leaseUntil, now,
		).Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			works = append(works, InboundWork{
				ID: row.ID, ConnectionID: row.ConnectionID, BusinessID: row.BusinessID,
				ProviderMessageID: row.ProviderMessageID, Payload: row.Payload,
				Attempts: row.Attempts, MaxAttempts: row.MaxAttempts,
			})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("claim inbound work: %w", err)
	}
	return works, nil
}

func (r *GormRepository) CompleteInboundWork(ctx context.Context, workID uuid.UUID, workerID string) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Exec(
		`UPDATE inbound_work_items
		    SET status='completed', locked_by='', lease_expires_at=NULL,
		        processed_at=?, last_error='', updated_at=?
		  WHERE id=? AND locked_by=? AND status='processing'`,
		now, now, workID, workerID,
	)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("inbound work lease was lost")
	}
	return nil
}

func (r *GormRepository) RetryInboundWork(ctx context.Context, workID uuid.UUID, workerID, errMsg string, retryAfter time.Duration) error {
	now := time.Now().UTC()
	next := now.Add(retryAfter)
	result := r.db.WithContext(ctx).Exec(
		`UPDATE inbound_work_items
		    SET status=CASE WHEN attempts >= max_attempts THEN 'failed' ELSE 'retry_wait' END,
		        next_attempt_at=?, locked_by='', lease_expires_at=NULL,
		        last_error=?, updated_at=?
		  WHERE id=? AND locked_by=? AND status='processing'`,
		next, errMsg, now, workID, workerID,
	)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("inbound work lease was lost")
	}
	return nil
}

func (r *GormRepository) CompleteInboundWorkByProvider(ctx context.Context, connectionID uuid.UUID, providerMessageID string) error {
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Exec(
		`UPDATE inbound_work_items
		    SET status='completed', locked_by='', lease_expires_at=NULL,
		        processed_at=?, last_error='', updated_at=?
		  WHERE connection_id=? AND provider_message_id=?`,
		now, now, connectionID, providerMessageID,
	).Error
}

func (r *GormRepository) CreateDelivery(ctx context.Context, delivery *models.ChannelMessageDelivery) error {
	if err := r.db.WithContext(ctx).Create(delivery).Error; err != nil {
		return fmt.Errorf("create delivery: %w", err)
	}
	return nil
}

func (r *GormRepository) FindWebhookEventByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string) (*models.ChannelWebhookEvent, error) {
	var event models.ChannelWebhookEvent
	err := r.db.WithContext(ctx).
		Where("connection_id = ? AND provider_message_id = ?", connectionID, providerMessageID).
		First(&event).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load webhook event: %w", err)
	}
	return &event, nil
}

func (r *GormRepository) ByPhoneNumberID(ctx context.Context, phoneNumberID string) (*models.ChannelConnection, error) {
	var connection models.ChannelConnection
	err := r.db.WithContext(ctx).
		Where("phone_number_id = ?", strings.TrimSpace(phoneNumberID)).
		Order("created_at ASC").
		First(&connection).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load connection by phone number id: %w", err)
	}
	return &connection, nil
}

func (r *GormRepository) DeliveryByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string) (*models.ChannelMessageDelivery, error) {
	var delivery models.ChannelMessageDelivery
	err := r.db.WithContext(ctx).Where("connection_id = ? AND provider_message_id = ?", connectionID, providerMessageID).First(&delivery).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load delivery: %w", err)
	}
	return &delivery, nil
}

func (r *GormRepository) UpdateDeliveryStatusByProviderID(ctx context.Context, connectionID uuid.UUID, providerMessageID string, status models.ChannelMessageDeliveryStatus, lastError string) error {
	result := r.db.WithContext(ctx).
		Model(&models.ChannelMessageDelivery{}).
		Where("connection_id = ? AND provider_message_id = ?", connectionID, providerMessageID).
		Updates(map[string]any{
			"status":     status,
			"last_error": lastError,
			"updated_at": time.Now().UTC(),
		})
	if result.Error != nil {
		return fmt.Errorf("update message delivery status: %w", result.Error)
	}
	return nil
}

// FirstBusinessID returns the oldest business. It is only used to attach a
// local Meta test number when no explicit business ID is configured.
func (r *GormRepository) FirstBusinessID(ctx context.Context) (uuid.UUID, error) {
	var business models.Business
	err := r.db.WithContext(ctx).Order("created_at ASC").First(&business).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return uuid.Nil, nil
		}
		return uuid.Nil, fmt.Errorf("load first business: %w", err)
	}
	return business.ID, nil
}

func (r *GormRepository) MetaUserCredentials(ctx context.Context) ([]models.ChannelCredential, error) {
	var credentials []models.ChannelCredential
	if err := r.db.WithContext(ctx).Where("credential_type = ?", string(models.ChannelCredentialTypeMetaUserID)).Find(&credentials).Error; err != nil {
		return nil, fmt.Errorf("load meta user credentials: %w", err)
	}
	return credentials, nil
}

func (r *GormRepository) HardDeleteConnection(ctx context.Context, connectionID uuid.UUID) error {
	result := r.db.WithContext(ctx).Unscoped().Delete(&models.ChannelConnection{}, "id = ?", connectionID)
	if result.Error != nil {
		return fmt.Errorf("hard delete connection: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("connection not found"))
	}
	return nil
}

func (r *GormRepository) CreateOrGetActiveMetaDeletion(ctx context.Context, req *models.MetaDataDeletionRequest) (*models.MetaDataDeletionRequest, error) {
	var existing models.MetaDataDeletionRequest
	foundExisting := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "meta_deletion:"+req.ProviderUserHash).Error; err != nil {
			return err
		}
		err := tx.Where("provider_user_hash = ? AND status IN ?", req.ProviderUserHash, []string{"received", "processing"}).
			Order("created_at DESC").First(&existing).Error
		if err == nil {
			foundExisting = true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return tx.Create(req).Error
	})
	if err != nil {
		return nil, fmt.Errorf("create or reuse meta deletion request: %w", err)
	}
	if foundExisting {
		return &existing, nil
	}
	return nil, nil
}

func (r *GormRepository) UpdateMetaDeletionRequest(ctx context.Context, req *models.MetaDataDeletionRequest) error {
	if err := r.db.WithContext(ctx).Save(req).Error; err != nil {
		return fmt.Errorf("update meta deletion request: %w", err)
	}
	return nil
}

func (r *GormRepository) MetaDeletionRequestByCode(ctx context.Context, confirmationCode string) (*models.MetaDataDeletionRequest, error) {
	var req models.MetaDataDeletionRequest
	err := r.db.WithContext(ctx).First(&req, "confirmation_code = ?", confirmationCode).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load meta deletion request: %w", err)
	}
	return &req, nil
}

func (r *GormRepository) MetaDeletionRequestsByHash(ctx context.Context, hash string) ([]models.MetaDataDeletionRequest, error) {
	var requests []models.MetaDataDeletionRequest
	if err := r.db.WithContext(ctx).
		Where("provider_user_hash = ?", hash).
		Order("created_at DESC").Limit(20).Find(&requests).Error; err != nil {
		return nil, fmt.Errorf("load meta deletion requests by hash: %w", err)
	}
	return requests, nil
}

func (r *GormRepository) ListDueMetaDeletionRequests(ctx context.Context, now time.Time, limit, maxAttempts int) ([]models.MetaDataDeletionRequest, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	staleBefore := now.Add(-15 * time.Minute)
	var requests []models.MetaDataDeletionRequest
	err := r.db.WithContext(ctx).
		Where(
			"status = ? OR (status = ? AND attempts < ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)) "+
				"OR (status = ? AND updated_at < ?)",
			metaDeletionStatusReceived, metaDeletionStatusFailed, maxAttempts, now,
			metaDeletionStatusProcessing, staleBefore,
		).
		Order("created_at ASC").Limit(limit).Find(&requests).Error
	if err != nil {
		return nil, fmt.Errorf("list due meta deletion requests: %w", err)
	}
	return requests, nil
}

func (r *GormRepository) ClaimDueMetaDeletionRequest(ctx context.Context, id uuid.UUID, now time.Time, maxAttempts int) (*models.MetaDataDeletionRequest, error) {
	var claimed models.MetaDataDeletionRequest
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var req models.MetaDataDeletionRequest
		err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			First(&req, "id = ?", id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		staleBefore := now.Add(-15 * time.Minute)
		eligible := req.Status == metaDeletionStatusReceived ||
			(req.Status == metaDeletionStatusFailed && req.Attempts < maxAttempts &&
				(req.NextAttemptAt == nil || !now.Before(*req.NextAttemptAt))) ||
			(req.Status == metaDeletionStatusProcessing && req.UpdatedAt.Before(staleBefore))
		if !eligible {
			return nil
		}
		attempts := req.Attempts + 1
		if err := tx.Model(&models.MetaDataDeletionRequest{}).Where("id = ?", req.ID).
			Updates(map[string]any{
				"status": metaDeletionStatusProcessing, "attempts": attempts,
				"updated_at": now, "last_error": "",
			}).Error; err != nil {
			return err
		}
		req.Status = metaDeletionStatusProcessing
		req.Attempts = attempts
		req.UpdatedAt = now
		req.LastError = ""
		claimed = req
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("claim meta deletion request: %w", err)
	}
	if claimed.ID == uuid.Nil {
		return nil, nil
	}
	return &claimed, nil
}
