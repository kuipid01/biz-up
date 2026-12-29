package config

import (
	stderrors "errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/kuipid01/bizup/internal/platform/crypto"
)

type DbConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	Name     string `json:"name"`
	Secure   bool   `json:"secure"`
}

func (cfg DbConfig) URL() string {
	sslmode := "disable"
	if cfg.Secure {
		sslmode = "require"
	}

	return (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(cfg.User, cfg.Password),
		Host:     net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Path:     "/" + cfg.Name,
		RawQuery: url.Values{"sslmode": []string{sslmode}}.Encode(),
	}).String()
}

type Config struct {
	AppName                 string `json:"app_name"`
	Environment             string `json:"environment"`
	Port                    int    `json:"port"`
	JWTSecret               string `json:"-"`
	CredentialEncryptionKey string `json:"-"`
	GoogleClientID          string `json:"-"`
	GoogleClientSecret      string `json:"-"`
	GoogleRedirectURL       string `json:"-"`
	ImportStorageDir        string `json:"-"`
	ExportStorageDir        string `json:"-"`
	MediaProvider           string `json:"-"`
	SpacesKey               string `json:"-"`
	SpacesSecret            string `json:"-"`
	SpacesRegion            string `json:"-"`
	SpacesBucket            string `json:"-"`
	SpacesEndpoint          string `json:"-"`
	SpacesCDNEndpoint       string `json:"-"`
	SpacesPrefix            string `json:"-"`
	CloudinaryCloudName     string `json:"-"`
	CloudinaryAPIKey        string `json:"-"`
	CloudinaryAPISecret     string `json:"-"`
	CloudinaryFolder        string `json:"-"`
	MailProvider            string `json:"-"`
	BrevoAPIKey             string `json:"-"`
	MailFrom                string `json:"-"`
	MailFromName            string `json:"-"`
	// MailSendLive mirrors MAIL_SEND_LIVE. When false every send is printed to
	// the console instead of being delivered.
	MailSendLive            bool   `json:"-"`
	PaystackSecretKey       string `json:"-"`
	PaystackBaseURL         string `json:"-"`
	DPOCompanyToken         string `json:"-"`
	DPOServiceType          string `json:"-"`
	DPOBaseURL              string `json:"-"`
	DPOPayURL               string `json:"-"`
	WalletMinFundingMinor   int64  `json:"wallet_min_funding_minor"`
	WalletAlertEmail        string `json:"-"`
	WalletCallbackURL       string `json:"-"`
	SubscriptionCallbackURL string `json:"-"`
	// WalletIntentTTL closes unpaid funding intents after this long.
	WalletIntentTTL time.Duration `json:"-"`
	// WalletJanitorInterval is how often the expiry pass runs.
	WalletJanitorInterval time.Duration `json:"-"`
	GeminiAPIKey          string        `json:"-"`
	GeminiModel           string        `json:"-"`
	GeminiBaseURL         string        `json:"-"`
	OpenAIAPIKey          string        `json:"-"`
	OpenAIModel           string        `json:"-"`
	OpenAIBaseURL         string        `json:"-"`
	AIProvider            string        `json:"-"`
	AIAnalystMaxDatasets  int           `json:"-"`
	// Meta WhatsApp Cloud API. Phase 1 uses a Meta test number; the same
	// settings carry over to a production number after app review.
	MetaAppID                  string `json:"-"`
	MetaAppSecret              string `json:"-"`
	MetaGraphVersion           string `json:"-"`
	MetaWhatsAppVerifyToken    string `json:"-"`
	MetaWhatsAppToken          string `json:"-"`
	MetaWhatsAppPhoneNumberID  string `json:"-"`
	MetaWhatsAppBusinessID     string `json:"-"`
	MetaEmbeddedSignupConfigID string `json:"-"`
	MetaWhatsAppDisplayName    string `json:"-"`
	// Approved template names for the 24h-window fallback. Defaults match
	// the templates the team creates in Meta Business Manager.
	MetaTemplateOrderConfirmed  string `json:"-"`
	MetaTemplateDeliveryUpdate  string `json:"-"`
	MetaTemplatePaymentReminder string `json:"-"`
	MetaTemplateAbandonedCart   string `json:"-"`
	// Termii places automated voice calls to riders (ping channel "call").
	TermiiAPIKey  string `json:"-"`
	TermiiBaseURL string `json:"-"`
	// TermiiVoicePriceMinor is the store-wallet debit for one call, in kobo.
	// Zero means the platform absorbs the cost.
	TermiiVoicePriceMinor int64  `json:"-"`
	PublicAPIBaseURL      string `json:"-"`
	// PublicWebURL is the public web address used in email links and for the
	// Biztika logo images. It defaults to the first CORS origin in dev.
	PublicWebURL string `json:"-"`
	// EmailLogoURL and EmailLogoDarkURL are the absolute https addresses of
	// the Biztika logo images in every email. They may point at Cloudinary
	// or at files served from the web app; empty means a text fallback.
	EmailLogoURL     string `json:"-"`
	EmailLogoDarkURL string `json:"-"`
	// PlatformAdminEmails bootstraps internal billing/pricing administrators.
	PlatformAdminEmails []string `json:"-"`
	// RedisURL enables the shared authorization cache. Empty falls back to an
	// in-process cache for local development; production sets REDIS_URL.
	RedisURL       string   `json:"-"`
	DatabaseConfig DbConfig `json:"database_config"`
	LogLevel       string   `json:"log_level"`
	// LogPayloads controls how much event payload detail reaches the log:
	// off, summary (production default) or full (development default).
	LogPayloads string `json:"log_payloads"`
	// WorkflowWorkers bounds concurrent event processing per batch.
	WorkflowWorkers    int      `json:"workflow_workers"`
	CORSAllowedOrigins []string `json:"cors_allowed_origins"`

	// Conversation pipeline settings (durable conversation queue, AI turn
	// workers, and the independent outbound delivery workers).
	ConversationWorkers            int           `json:"conversation_workers"`
	ConversationClaimBatch         int           `json:"conversation_claim_batch"`
	ConversationMaxBatch           int           `json:"conversation_max_batch"`
	ConversationMaxAttempts        int           `json:"conversation_max_attempts"`
	ConversationCoalesce           time.Duration `json:"conversation_coalesce_window"`
	ConversationLease              time.Duration `json:"conversation_turn_lease"`
	ConversationLeaseRenewInterval time.Duration `json:"conversation_turn_lease_renew_interval"`
	OutboundWorkers                int           `json:"outbound_workers"`
	OutboundMaxAttempts            int           `json:"outbound_max_attempts"`
	WhatsAppRatePerSecond          float64       `json:"whatsapp_rate_per_second"`
	GeminiMaxConcurrent            int           `json:"gemini_max_concurrent"`
	GeminiRequestsPerMinute        int           `json:"gemini_requests_per_minute"`
	GeminiInputTokensPerMinute     int           `json:"gemini_input_tokens_per_minute"`
	GeminiCooldown                 time.Duration `json:"gemini_cooldown"`
}

func Load() (*Config, error) {
	for _, path := range []string{".env", "../.env"} {
		if err := godotenv.Load(path); err != nil && !stderrors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("load environment file %s: %w", path, err)
		}
	}

	port, err := parsePort(os.Getenv("PORT"), 8080)
	if err != nil {
		return nil, err
	}

	dbPort, err := parsePort(os.Getenv("DB_PORT"), 5432)
	if err != nil {
		return nil, fmt.Errorf("DB_PORT must be an integer: %w", err)
	}
	dbSecure, err := parseBool(os.Getenv("DB_SECURE"), false)
	if err != nil {
		return nil, fmt.Errorf("DB_SECURE: %w", err)
	}
	corsOrigins, err := parseCORSOrigins(os.Getenv("CORS_ALLOWED_ORIGINS"))
	if err != nil {
		return nil, err
	}
	envVal := strings.TrimSpace(os.Getenv("ENVIRONMENT"))
	if envVal == "" {
		envVal = strings.TrimSpace(os.Getenv("NODE_ENV"))
	}
	environment := GetEnv(envVal, "development")
	mailFrom := strings.TrimSpace(os.Getenv("MAIL_FROM"))
	if mailFrom == "" {
		mailFrom = strings.TrimSpace(os.Getenv("BREVO_SENDER_EMAIL"))
	}
	if mailFrom == "" {
		mailFrom = strings.TrimSpace(os.Getenv("BREVO_SENDER"))
	}
	mailFromName := GetEnv(os.Getenv("MAIL_FROM_NAME"),
		GetEnv(os.Getenv("BREVO_SENDER_NAME"), GetEnv(os.Getenv("APP_NAME"), "MyApp")))
	brevoAPIKey := strings.TrimSpace(os.Getenv("BREVO_API_KEY"))
	// MAIL_SEND_LIVE defaults to true so configured providers deliver mail.
	// Set it to false to print every message to the console instead.
	mailSendLive, err := parseBool(os.Getenv("MAIL_SEND_LIVE"), true)
	if err != nil {
		return nil, fmt.Errorf("MAIL_SEND_LIVE: %w", err)
	}
	// An explicit MAIL_PROVIDER always wins. Otherwise configured Brevo
	// credentials mean live delivery; without them development keeps the
	// console outbox and production still defaults to Brevo so a missing key
	// fails loudly at startup.
	defaultMailProvider := "demo"
	if strings.EqualFold(environment, "production") || (brevoAPIKey != "" && mailFrom != "") {
		defaultMailProvider = "brevo"
	}

	walletMin, err := parseInt64(os.Getenv("WALLET_MIN_FUNDING_MINOR"), 100000)
	if err != nil {
		return nil, fmt.Errorf("WALLET_MIN_FUNDING_MINOR must be an integer: %w", err)
	}
	walletIntentTTL := parseDuration(os.Getenv("WALLET_INTENT_TTL"), 24*time.Hour)
	walletJanitorInterval := parseDuration(os.Getenv("WALLET_JANITOR_INTERVAL"), 15*time.Minute)
	workflowWorkers, err := parseIntRange(os.Getenv("WORKFLOW_WORKERS"), 4, 1, 32)
	if err != nil {
		return nil, fmt.Errorf("WORKFLOW_WORKERS: %w", err)
	}
	aiAnalystMaxDatasets, err := parseIntRange(os.Getenv("AI_ANALYST_MAX_DATASETS"), 5, 1, 10)
	if err != nil {
		return nil, fmt.Errorf("AI_ANALYST_MAX_DATASETS: %w", err)
	}
	convWorkers, err := parseIntRange(os.Getenv("CONVERSATION_WORKERS"), 8, 1, 128)
	if err != nil {
		return nil, fmt.Errorf("CONVERSATION_WORKERS: %w", err)
	}
	convClaimBatch, err := parseIntRange(os.Getenv("CONVERSATION_CLAIM_BATCH"), 4, 1, 100)
	if err != nil {
		return nil, fmt.Errorf("CONVERSATION_CLAIM_BATCH: %w", err)
	}
	convMaxBatch, err := parseIntRange(os.Getenv("CONVERSATION_MAX_BATCH"), 20, 1, 200)
	if err != nil {
		return nil, fmt.Errorf("CONVERSATION_MAX_BATCH: %w", err)
	}
	convMaxAttempts, err := parseIntRange(os.Getenv("CONVERSATION_MAX_ATTEMPTS"), 5, 1, 20)
	if err != nil {
		return nil, fmt.Errorf("CONVERSATION_MAX_ATTEMPTS: %w", err)
	}
	outboundWorkers, err := parseIntRange(os.Getenv("OUTBOUND_WORKERS"), 8, 1, 128)
	if err != nil {
		return nil, fmt.Errorf("OUTBOUND_WORKERS: %w", err)
	}
	outboundMaxAttempts, err := parseIntRange(os.Getenv("OUTBOUND_MAX_ATTEMPTS"), 6, 1, 20)
	if err != nil {
		return nil, fmt.Errorf("OUTBOUND_MAX_ATTEMPTS: %w", err)
	}
	geminiConcurrent, err := parseIntRange(os.Getenv("GEMINI_MAX_CONCURRENT"), 16, 1, 512)
	if err != nil {
		return nil, fmt.Errorf("GEMINI_MAX_CONCURRENT: %w", err)
	}
	geminiRPM := 0
	if raw := strings.TrimSpace(os.Getenv("GEMINI_REQUESTS_PER_MINUTE")); raw != "" {
		geminiRPM, err = strconv.Atoi(raw)
		if err != nil || geminiRPM < 0 {
			return nil, fmt.Errorf("GEMINI_REQUESTS_PER_MINUTE must be a non-negative integer")
		}
	}
	geminiTPM := 0
	if raw := strings.TrimSpace(os.Getenv("GEMINI_INPUT_TOKENS_PER_MINUTE")); raw != "" {
		geminiTPM, err = strconv.Atoi(raw)
		if err != nil || geminiTPM < 0 {
			return nil, fmt.Errorf("GEMINI_INPUT_TOKENS_PER_MINUTE must be a non-negative integer")
		}
	}
	waRate := 80.0
	if raw := strings.TrimSpace(os.Getenv("WHATSAPP_RATE_PER_SECOND")); raw != "" {
		waRate, err = strconv.ParseFloat(raw, 64)
		if err != nil || waRate < 0 {
			return nil, fmt.Errorf("WHATSAPP_RATE_PER_SECOND must be a non-negative number")
		}
	}
	conversationCoalesce := parseDuration(os.Getenv("CONVERSATION_COALESCE_WINDOW"), 1500*time.Millisecond)
	conversationLease := parseDuration(os.Getenv("CONVERSATION_TURN_LEASE"), 2*time.Minute)
	conversationLeaseRenew := parseDuration(os.Getenv("AI_LEASE_RENEW_INTERVAL"), 30*time.Second)
	geminiCooldown := parseDuration(os.Getenv("GEMINI_COOLDOWN"), 20*time.Second)
	cfg := &Config{
		AppName:                     GetEnv(os.Getenv("APP_NAME"), "MyApp"),
		Environment:                 environment,
		Port:                        port,
		JWTSecret:                   os.Getenv("JWT_SECRET"),
		CredentialEncryptionKey:     strings.TrimSpace(os.Getenv("CREDENTIAL_ENCRYPTION_KEY")),
		GoogleClientID:              os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret:          os.Getenv("GOOGLE_CLIENT_SECRET"),
		GoogleRedirectURL:           os.Getenv("GOOGLE_REDIRECT_URL"),
		ImportStorageDir:            GetEnv(os.Getenv("IMPORT_STORAGE_DIR"), "var/imports"),
		ExportStorageDir:            GetEnv(os.Getenv("EXPORT_STORAGE_DIR"), "var/exports"),
		MediaProvider:               strings.ToLower(strings.TrimSpace(GetEnv(os.Getenv("MEDIA_PROVIDER"), "cloudinary"))),
		SpacesKey:                   strings.TrimSpace(os.Getenv("DO_SPACES_KEY")),
		SpacesSecret:                strings.TrimSpace(os.Getenv("DO_SPACES_SECRET")),
		SpacesRegion:                strings.TrimSpace(os.Getenv("DO_SPACES_REGION")),
		SpacesBucket:                strings.TrimSpace(os.Getenv("DO_SPACES_BUCKET")),
		SpacesEndpoint:              strings.TrimSpace(os.Getenv("DO_SPACES_ENDPOINT")),
		SpacesCDNEndpoint:           strings.TrimSpace(os.Getenv("DO_SPACES_CDN_ENDPOINT")),
		SpacesPrefix:                strings.TrimSpace(os.Getenv("DO_SPACES_PREFIX")),
		CloudinaryCloudName:         strings.TrimSpace(os.Getenv("CLOUDINARY_CLOUD_NAME")),
		CloudinaryAPIKey:            strings.TrimSpace(os.Getenv("CLOUDINARY_API_KEY")),
		CloudinaryAPISecret:         strings.TrimSpace(os.Getenv("CLOUDINARY_API_SECRET")),
		CloudinaryFolder:            GetEnv(strings.TrimSpace(os.Getenv("CLOUDINARY_FOLDER")), "bizup"),
		MailProvider:                strings.ToLower(strings.TrimSpace(GetEnv(os.Getenv("MAIL_PROVIDER"), defaultMailProvider))),
		BrevoAPIKey:                 brevoAPIKey,
		MailFrom:                    mailFrom,
		MailFromName:                mailFromName,
		MailSendLive:                mailSendLive,
		PaystackSecretKey:           paystackSecretKey(),
		PaystackBaseURL:             GetEnv(strings.TrimSpace(os.Getenv("PAYSTACK_BASE_URL")), "https://api.paystack.co"),
		DPOCompanyToken:             strings.TrimSpace(os.Getenv("DPO_COMPANY_TOKEN")),
		DPOServiceType:              strings.TrimSpace(os.Getenv("DPO_SERVICE_TYPE")),
		DPOBaseURL:                  GetEnv(strings.TrimSpace(os.Getenv("DPO_BASE_URL")), "https://secure.3gdirectpay.com/API/v6/"),
		DPOPayURL:                   GetEnv(strings.TrimSpace(os.Getenv("DPO_PAY_URL")), "https://secure.3gdirectpay.com/payv2.php"),
		WalletMinFundingMinor:       walletMin,
		WalletAlertEmail:            strings.TrimSpace(os.Getenv("WALLET_ALERT_EMAIL")),
		WalletCallbackURL:           walletCallbackURL(strings.TrimSpace(os.Getenv("WALLET_CALLBACK_URL")), publicWebURL(os.Getenv("PUBLIC_WEB_URL"), corsOrigins)),
		SubscriptionCallbackURL:     subscriptionCallbackURL(strings.TrimSpace(os.Getenv("SUBSCRIPTION_CALLBACK_URL")), walletCallbackURL(strings.TrimSpace(os.Getenv("WALLET_CALLBACK_URL")), publicWebURL(os.Getenv("PUBLIC_WEB_URL"), corsOrigins))),
		WalletIntentTTL:             walletIntentTTL,
		WalletJanitorInterval:       walletJanitorInterval,
		GeminiAPIKey:                strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModel:                 GetEnv(strings.TrimSpace(os.Getenv("GEMINI_MODEL")), "gemini-3.8-flash"),
		GeminiBaseURL:               GetEnv(strings.TrimSpace(os.Getenv("GEMINI_BASE_URL")), "https://generativelanguage.googleapis.com/v1beta"),
		OpenAIAPIKey:                strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		OpenAIModel:                 GetEnv(strings.TrimSpace(os.Getenv("OPENAI_MODEL")), "gpt-4o-mini"),
		OpenAIBaseURL:               GetEnv(strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")), "https://api.openai.com/v1"),
		AIProvider:                  strings.ToLower(strings.TrimSpace(os.Getenv("AI_PROVIDER"))),
		AIAnalystMaxDatasets:        aiAnalystMaxDatasets,
		MetaAppID:                   strings.TrimSpace(os.Getenv("META_APP_ID")),
		MetaAppSecret:               strings.TrimSpace(os.Getenv("META_APP_SECRET")),
		MetaGraphVersion:            GetEnv(strings.TrimSpace(os.Getenv("META_GRAPH_VERSION")), "v21.0"),
		MetaWhatsAppVerifyToken:     strings.TrimSpace(os.Getenv("META_WHATSAPP_VERIFY_TOKEN")),
		MetaWhatsAppToken:           strings.TrimSpace(os.Getenv("META_WHATSAPP_TOKEN")),
		MetaWhatsAppPhoneNumberID:   strings.TrimSpace(os.Getenv("META_WHATSAPP_PHONE_NUMBER_ID")),
		MetaWhatsAppBusinessID:      strings.TrimSpace(os.Getenv("META_WHATSAPP_BUSINESS_ID")),
		MetaEmbeddedSignupConfigID:  strings.TrimSpace(os.Getenv("META_EMBEDDED_SIGNUP_CONFIG_ID")),
		MetaWhatsAppDisplayName:     strings.TrimSpace(os.Getenv("META_WHATSAPP_DISPLAY_NAME")),
		MetaTemplateOrderConfirmed:  GetEnv(strings.TrimSpace(os.Getenv("META_TEMPLATE_ORDER_CONFIRMED")), "order_confirmed"),
		MetaTemplateDeliveryUpdate:  GetEnv(strings.TrimSpace(os.Getenv("META_TEMPLATE_DELIVERY_UPDATE")), "delivery_update"),
		MetaTemplatePaymentReminder: GetEnv(strings.TrimSpace(os.Getenv("META_TEMPLATE_PAYMENT_REMINDER")), "payment_reminder"),
		MetaTemplateAbandonedCart:   GetEnv(strings.TrimSpace(os.Getenv("META_TEMPLATE_ABANDONED_CART")), "abandoned_cart"),
		TermiiAPIKey:                strings.TrimSpace(os.Getenv("TERMII_API_KEY")),
		TermiiBaseURL:               GetEnv(strings.TrimSpace(os.Getenv("TERMII_BASE_URL")), "https://api.ng.termii.com"),
		TermiiVoicePriceMinor:       termiiVoicePrice(),
		PublicAPIBaseURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_API_BASE_URL")), "/"),
		PublicWebURL:                publicWebURL(os.Getenv("PUBLIC_WEB_URL"), corsOrigins),
		EmailLogoURL:                strings.TrimSpace(os.Getenv("EMAIL_LOGO_URL")),
		EmailLogoDarkURL:            strings.TrimSpace(os.Getenv("EMAIL_LOGO_DARK_URL")),
		PlatformAdminEmails:         splitList(os.Getenv("PLATFORM_ADMIN_EMAILS")),
		RedisURL:                    strings.TrimSpace(os.Getenv("REDIS_URL")),
		DatabaseConfig: DbConfig{
			Host:     GetEnv(os.Getenv("DB_HOST"), "localhost"),
			Port:     dbPort,
			User:     os.Getenv("DB_USER"),
			Password: os.Getenv("DB_PASSWORD"),
			Name:     os.Getenv("DB_NAME"),
			Secure:   dbSecure,
		},
		LogLevel:           GetEnv(os.Getenv("LOG_LEVEL"), "info"),
		LogPayloads:        strings.ToLower(strings.TrimSpace(os.Getenv("LOG_PAYLOADS"))),
		WorkflowWorkers:    workflowWorkers,
		CORSAllowedOrigins: corsOrigins,

		ConversationWorkers:            convWorkers,
		ConversationClaimBatch:         convClaimBatch,
		ConversationMaxBatch:           convMaxBatch,
		ConversationMaxAttempts:        convMaxAttempts,
		ConversationCoalesce:           conversationCoalesce,
		ConversationLease:              conversationLease,
		ConversationLeaseRenewInterval: conversationLeaseRenew,
		OutboundWorkers:                outboundWorkers,
		OutboundMaxAttempts:            outboundMaxAttempts,
		WhatsAppRatePerSecond:          waRate,
		GeminiMaxConcurrent:            geminiConcurrent,
		GeminiRequestsPerMinute:        geminiRPM,
		GeminiInputTokensPerMinute:     geminiTPM,
		GeminiCooldown:                 geminiCooldown,
	}
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	if err := cfg.ValidateGoogleOAuth(); err != nil {
		return nil, err
	}
	if err := cfg.ValidateMail(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func validateConfig(cfg *Config) error {
	if cfg.AppName == "" {
		return fmt.Errorf("APP_NAME is required")
	}
	if cfg.Environment == "" {
		return fmt.Errorf("ENVIRONMENT is required")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return fmt.Errorf("PORT must be between 1 and 65535")
	}
	if strings.TrimSpace(cfg.DatabaseConfig.Host) == "" {
		return fmt.Errorf("DB_HOST is required")
	}
	if strings.TrimSpace(cfg.DatabaseConfig.User) == "" {
		return fmt.Errorf("DB_USER is required")
	}
	if strings.TrimSpace(cfg.DatabaseConfig.Name) == "" {
		return fmt.Errorf("DB_NAME is required")
	}
	if cfg.DatabaseConfig.Port < 1 || cfg.DatabaseConfig.Port > 65535 {
		return fmt.Errorf("DB_PORT must be between 1 and 65535")
	}
	switch cfg.MediaProvider {
	case "cloudinary", "spaces", "none":
	default:
		return fmt.Errorf("MEDIA_PROVIDER must be cloudinary, spaces, or none")
	}
	switch strings.ToLower(cfg.LogLevel) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, or error")
	}
	switch cfg.LogPayloads {
	case "", "off", "summary", "full":
	default:
		return fmt.Errorf("LOG_PAYLOADS must be one of off, summary, or full")
	}
	// Zero means "use the engine default"; only an explicit out-of-range
	// value is rejected.
	if cfg.WorkflowWorkers < 0 || cfg.WorkflowWorkers > 32 {
		return fmt.Errorf("WORKFLOW_WORKERS must be between 1 and 32")
	}
	if len(cfg.CORSAllowedOrigins) == 0 {
		return fmt.Errorf("CORS_ALLOWED_ORIGINS must contain at least one origin")
	}
	for _, origin := range cfg.CORSAllowedOrigins {
		parsed, err := url.Parse(origin)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
			parsed.Host == "" || parsed.User != nil || parsed.Path != "" ||
			parsed.RawQuery != "" || parsed.Fragment != "" || origin == "*" {
			return fmt.Errorf("CORS_ALLOWED_ORIGINS contains an invalid origin %q", origin)
		}
	}
	return nil
}

func (cfg *Config) ValidateJWTSecret() error {
	if len(cfg.JWTSecret) < 32 {
		return fmt.Errorf("JWT_SECRET must be at least 32 bytes")
	}
	return nil
}

func (cfg *Config) ValidateCredentialEncryptionKey() error {
	if cfg.CredentialEncryptionKey == "" {
		if strings.EqualFold(cfg.Environment, "production") {
			return fmt.Errorf("CREDENTIAL_ENCRYPTION_KEY is required in production: must be a 32-byte key (raw, hex, or base64)")
		}
		return fmt.Errorf("CREDENTIAL_ENCRYPTION_KEY is required: provide a 32-byte key (raw, hex, or base64) to encrypt merchant credentials at rest")
	}

	if _, err := crypto.ParseKey(cfg.CredentialEncryptionKey); err != nil {
		return fmt.Errorf("invalid CREDENTIAL_ENCRYPTION_KEY: %w", err)
	}
	return nil
}

func (cfg *Config) ValidateGoogleOAuth() error {
	configured := cfg.GoogleClientID != "" ||
		cfg.GoogleClientSecret != "" ||
		cfg.GoogleRedirectURL != ""
	if !configured {
		return nil
	}
	if cfg.GoogleClientID == "" || cfg.GoogleClientSecret == "" || cfg.GoogleRedirectURL == "" {
		return fmt.Errorf("GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET, and GOOGLE_REDIRECT_URL must all be configured")
	}
	redirectURL, err := url.Parse(cfg.GoogleRedirectURL)
	if err != nil || redirectURL.Host == "" ||
		(redirectURL.Scheme != "https" && !(redirectURL.Scheme == "http" && isLocalHost(redirectURL.Hostname()))) ||
		redirectURL.User != nil || redirectURL.Fragment != "" {
		return fmt.Errorf("GOOGLE_REDIRECT_URL must be an HTTPS URL (HTTP is allowed for localhost development)")
	}
	return nil
}

func (cfg *Config) ValidateMail() error {
	switch cfg.MailProvider {
	case "demo":
		if strings.EqualFold(cfg.Environment, "production") {
			return fmt.Errorf("MAIL_PROVIDER=demo cannot be used in production")
		}
	case "brevo":
		if strings.TrimSpace(cfg.BrevoAPIKey) == "" {
			return fmt.Errorf("BREVO_API_KEY is required when MAIL_PROVIDER=brevo")
		}
		from, err := mail.ParseAddress(cfg.MailFrom)
		if err != nil || from.Address != cfg.MailFrom {
			return fmt.Errorf("MAIL_FROM must be a valid email address when MAIL_PROVIDER=brevo")
		}
	default:
		return fmt.Errorf("MAIL_PROVIDER must be demo or brevo")
	}
	return nil
}

func parseInt64(value string, fallback int64) (int64, error) {
	if strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, err
	}
	if parsed < 1 {
		return 0, fmt.Errorf("value must be positive")
	}
	return parsed, nil
}

func parseIntRange(value string, fallback, minValue, maxValue int) (int, error) {
	if strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("value must be an integer")
	}
	if parsed < minValue || parsed > maxValue {
		return 0, fmt.Errorf("value must be between %d and %d", minValue, maxValue)
	}
	return parsed, nil
}

func isLocalHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// walletCallbackURL returns the explicit wallet return address, or builds it
// from the public web address. Paystack needs this address to send the
// browser back to the wallet page after payment. Without it, Paystack shows
// its own success page and the user never returns. The /wallet page forwards
// the payment reference to the business wallet, so one fixed address works
// for every workspace.
func walletCallbackURL(explicit, publicWeb string) string {
	if value := strings.TrimSpace(explicit); value != "" {
		return value
	}
	origin := strings.TrimRight(strings.TrimSpace(publicWeb), "/")
	if origin == "" {
		return ""
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.Path = "/wallet"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func subscriptionCallbackURL(explicit, walletCallback string) string {
	if explicit != "" {
		return explicit
	}
	if walletCallback == "" {
		return ""
	}
	parsed, err := url.Parse(walletCallback)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.Path = "/billing/subscription"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// termiiVoicePrice reads the wallet price of one automated call. Blank or
// invalid values mean the platform absorbs the cost (0).
func termiiVoicePrice() int64 {
	value := strings.TrimSpace(os.Getenv("TERMII_VOICE_PRICE_MINOR"))
	if value == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 0 {
		return 0
	}
	return parsed
}

func GetEnv(value, defaultValue string) string {
	if value != "" {
		return value
	}
	return defaultValue
}

func parsePort(value string, defaultValue int) (int, error) {
	if value == "" {
		return defaultValue, nil
	}

	port, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("port must be an integer: %w", err)
	}
	return port, nil
}

func parseBool(value string, defaultValue bool) (bool, error) {
	if value == "" {
		return defaultValue, nil
	}
	boolValue, err := strconv.ParseBool(value)
	if err != nil {
		return false, err
	}
	return boolValue, nil
}

func splitList(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func parseCORSOrigins(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return []string{
			"http://localhost:3000",
			"http://localhost:3001",
			"http://localhost:5173",
		}, nil
	}

	var origins []string
	for _, origin := range strings.Split(value, ",") {
		origin = strings.TrimSpace(origin)
		if origin == "" {
			return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS must be a comma-separated list of origins")
		}
		origins = append(origins, origin)
	}
	return origins, nil
}

// publicWebURL returns the explicit PUBLIC_WEB_URL when set, otherwise the
// first CORS origin. It is only a fallback default for development; a
// production deployment should set PUBLIC_WEB_URL.
func publicWebURL(explicit string, corsOrigins []string) string {
	if value := strings.TrimRight(strings.TrimSpace(explicit), "/"); value != "" {
		return value
	}
	if len(corsOrigins) > 0 {
		return strings.TrimRight(corsOrigins[0], "/")
	}
	return ""
}

// parseDuration reads a Go duration ("24h", "15m") and falls back when blank
// or invalid, so a typo never disables a background job.
func parseDuration(value string, fallback time.Duration) time.Duration {
	if parsed, err := time.ParseDuration(strings.TrimSpace(value)); err == nil && parsed > 0 {
		return parsed
	}
	return fallback
}

// paystackSecretKey returns the Paystack secret for the active mode. PAYSTACK_MODE
// selects "test" (sandbox) or "live" (default). The live key is preferred when
// present, falling back to the test key so a sandbox-only setup still works.
func paystackSecretKey() string {
	live := strings.TrimSpace(os.Getenv("PAYSTACK_SECRET_KEY"))
	test := strings.TrimSpace(os.Getenv("PAYSTACK_SECRET_KEY_TEST"))
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PAYSTACK_MODE"))) {
	case "test", "sandbox":
		if test != "" {
			return test
		}
		return live
	default:
		if live != "" {
			return live
		}
		return test
	}
}
