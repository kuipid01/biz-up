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

	"github.com/joho/godotenv"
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
	AppName            string   `json:"app_name"`
	Environment        string   `json:"environment"`
	Port               int      `json:"port"`
	JWTSecret          string   `json:"-"`
	GoogleClientID     string   `json:"-"`
	GoogleClientSecret string   `json:"-"`
	GoogleRedirectURL  string   `json:"-"`
	ImportStorageDir   string   `json:"-"`
	SpacesKey          string   `json:"-"`
	SpacesSecret       string   `json:"-"`
	SpacesRegion       string   `json:"-"`
	SpacesBucket       string   `json:"-"`
	SpacesEndpoint     string   `json:"-"`
	SpacesCDNEndpoint  string   `json:"-"`
	SpacesPrefix       string   `json:"-"`
	MailProvider       string   `json:"-"`
	BrevoAPIKey        string   `json:"-"`
	MailFrom           string   `json:"-"`
	MailFromName       string   `json:"-"`
	DatabaseConfig     DbConfig `json:"database_config"`
	LogLevel           string   `json:"log_level"`
	CORSAllowedOrigins []string `json:"cors_allowed_origins"`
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
	environment := GetEnv(os.Getenv("ENVIRONMENT"), "development")
	defaultMailProvider := "demo"
	if strings.EqualFold(environment, "production") {
		defaultMailProvider = "brevo"
	}

	cfg := &Config{
		AppName:            GetEnv(os.Getenv("APP_NAME"), "MyApp"),
		Environment:        environment,
		Port:               port,
		JWTSecret:          os.Getenv("JWT_SECRET"),
		GoogleClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		GoogleRedirectURL:  os.Getenv("GOOGLE_REDIRECT_URL"),
		ImportStorageDir:   GetEnv(os.Getenv("IMPORT_STORAGE_DIR"), "var/imports"),
		SpacesKey:          strings.TrimSpace(os.Getenv("DO_SPACES_KEY")),
		SpacesSecret:       strings.TrimSpace(os.Getenv("DO_SPACES_SECRET")),
		SpacesRegion:       strings.TrimSpace(os.Getenv("DO_SPACES_REGION")),
		SpacesBucket:       strings.TrimSpace(os.Getenv("DO_SPACES_BUCKET")),
		SpacesEndpoint:     strings.TrimSpace(os.Getenv("DO_SPACES_ENDPOINT")),
		SpacesCDNEndpoint:  strings.TrimSpace(os.Getenv("DO_SPACES_CDN_ENDPOINT")),
		SpacesPrefix:       strings.TrimSpace(os.Getenv("DO_SPACES_PREFIX")),
		MailProvider:       strings.ToLower(strings.TrimSpace(GetEnv(os.Getenv("MAIL_PROVIDER"), defaultMailProvider))),
		BrevoAPIKey:        strings.TrimSpace(os.Getenv("BREVO_API_KEY")),
		MailFrom:           strings.TrimSpace(os.Getenv("MAIL_FROM")),
		MailFromName:       GetEnv(os.Getenv("MAIL_FROM_NAME"), GetEnv(os.Getenv("APP_NAME"), "MyApp")),
		DatabaseConfig: DbConfig{
			Host:     GetEnv(os.Getenv("DB_HOST"), "localhost"),
			Port:     dbPort,
			User:     os.Getenv("DB_USER"),
			Password: os.Getenv("DB_PASSWORD"),
			Name:     os.Getenv("DB_NAME"),
			Secure:   dbSecure,
		},
		LogLevel:           GetEnv(os.Getenv("LOG_LEVEL"), "info"),
		CORSAllowedOrigins: corsOrigins,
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
	switch strings.ToLower(cfg.LogLevel) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, or error")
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
		if strings.EqualFold(cfg.Environment, "development") {
			return fmt.Errorf("MAIL_PROVIDER must be demo in development")
		}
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

func isLocalHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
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

func parseCORSOrigins(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return []string{
			"http://localhost:3000",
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
