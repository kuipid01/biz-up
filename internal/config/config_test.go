package config

import (
	"reflect"
	"testing"
)

func TestParsePort(t *testing.T) {
	tests := []struct {
		name         string
		value        string
		defaultValue int
		want         int
		wantErr      bool
	}{
		{name: "default", defaultValue: 8080, want: 8080},
		{name: "configured", value: "9090", defaultValue: 8080, want: 9090},
		{name: "invalid", value: "9090port", defaultValue: 8080, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePort(tt.value, tt.defaultValue)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parsePort(%q) error = %v, wantErr %v", tt.value, err, tt.wantErr)
			}
			if err == nil && got != tt.want {
				t.Fatalf("parsePort(%q) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestValidateConfigRejectsInvalidLogLevel(t *testing.T) {
	cfg := &Config{
		AppName:     "test",
		Environment: "development",
		Port:        8080,
		DatabaseConfig: DbConfig{
			Host:     "localhost",
			Port:     5432,
			User:     "postgres",
			Password: "password",
			Name:     "test",
			Secure:   false,
		},
		LogLevel:           "verbose",
		CORSAllowedOrigins: []string{"http://localhost:3000"},
	}

	if err := validateConfig(cfg); err == nil {
		t.Fatal("validateConfig() accepted an invalid log level")
	}
}

func TestValidateConfigRejectsOutOfRangePort(t *testing.T) {
	cfg := &Config{
		AppName:     "test",
		Environment: "development",
		Port:        65536,
		DatabaseConfig: DbConfig{
			Host:     "localhost",
			Port:     5432,
			User:     "postgres",
			Password: "password",
			Name:     "test",
			Secure:   false,
		},
		LogLevel:           "info",
		CORSAllowedOrigins: []string{"http://localhost:3000"},
	}

	if err := validateConfig(cfg); err == nil {
		t.Fatal("validateConfig() accepted a port outside the TCP port range")
	}
}

func TestDbConfigURLUsesTCPAndEscapesCredentials(t *testing.T) {
	cfg := DbConfig{
		Host:     "localhost",
		Port:     5432,
		User:     "biz user",
		Password: "p@ss:word",
		Name:     "biztika",
	}

	got := cfg.URL()
	want := "postgres://biz%20user:p%40ss%3Aword@localhost:5432/biztika?sslmode=disable"
	if got != want {
		t.Fatalf("DbConfig.URL() = %q, want %q", got, want)
	}
}

func TestWalletCallbackURL(t *testing.T) {
	tests := []struct {
		name      string
		explicit  string
		publicWeb string
		want      string
	}{
		{name: "explicit wins", explicit: "https://app.example.com/return", publicWeb: "https://app.example.com", want: "https://app.example.com/return"},
		{name: "built from public web address", publicWeb: "https://app.example.com/", want: "https://app.example.com/wallet"},
		{name: "no address anywhere", want: ""},
		{name: "invalid public web address", publicWeb: "/relative", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := walletCallbackURL(tt.explicit, tt.publicWeb); got != tt.want {
				t.Fatalf("walletCallbackURL(%q, %q) = %q, want %q", tt.explicit, tt.publicWeb, got, tt.want)
			}
		})
	}
}

func TestSubscriptionCallbackURLFallsBackToWalletOrigin(t *testing.T) {
	got := subscriptionCallbackURL("", "https://app.example.com/wallet")
	want := "https://app.example.com/billing/subscription"
	if got != want {
		t.Fatalf("subscriptionCallbackURL() = %q, want %q", got, want)
	}
}

func TestParseCORSOrigins(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    []string
		wantErr bool
	}{
		{
			name: "development defaults",
			want: []string{"http://localhost:3000", "http://localhost:3001", "http://localhost:5173"},
		},
		{
			name:  "configured origins",
			value: "https://app.example.com, https://admin.example.com",
			want:  []string{"https://app.example.com", "https://admin.example.com"},
		},
		{
			name:    "empty origin",
			value:   "https://app.example.com,",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCORSOrigins(tt.value)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseCORSOrigins(%q) error = %v, wantErr %v", tt.value, err, tt.wantErr)
			}
			if err == nil && !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseCORSOrigins(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestValidateGoogleOAuth(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{name: "disabled", cfg: Config{}},
		{
			name: "localhost development",
			cfg: Config{
				GoogleClientID:     "client-id",
				GoogleClientSecret: "client-secret",
				GoogleRedirectURL:  "http://localhost:8080/api/v1/auth/google/callback",
			},
		},
		{
			name: "production HTTPS",
			cfg: Config{
				GoogleClientID:     "client-id",
				GoogleClientSecret: "client-secret",
				GoogleRedirectURL:  "https://api.example.com/api/v1/auth/google/callback",
			},
		},
		{
			name: "partial configuration",
			cfg: Config{
				GoogleClientID: "client-id",
			},
			wantErr: true,
		},
		{
			name: "remote HTTP",
			cfg: Config{
				GoogleClientID:     "client-id",
				GoogleClientSecret: "client-secret",
				GoogleRedirectURL:  "http://api.example.com/api/v1/auth/google/callback",
			},
			wantErr: true,
		},
		{
			name: "redirect with credentials",
			cfg: Config{
				GoogleClientID:     "client-id",
				GoogleClientSecret: "client-secret",
				GoogleRedirectURL:  "https://user:pass@api.example.com/callback",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.ValidateGoogleOAuth()
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateGoogleOAuth() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateMail(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{
			name: "development demo",
			cfg: Config{
				Environment:  "development",
				MailProvider: "demo",
			},
		},
		{
			name: "production demo rejected",
			cfg: Config{
				Environment:  "production",
				MailProvider: "demo",
			},
			wantErr: true,
		},
		{
			name: "Brevo credentials required",
			cfg: Config{
				Environment:  "production",
				MailProvider: "brevo",
			},
			wantErr: true,
		},
		{
			name: "Brevo accepted in development",
			cfg: Config{
				Environment:  "development",
				MailProvider: "brevo",
				BrevoAPIKey:  "test-api-key",
				MailFrom:     "orders@example.com",
			},
		},
		{
			name: "Brevo still requires credentials in development",
			cfg: Config{
				Environment:  "development",
				MailProvider: "brevo",
			},
			wantErr: true,
		},
		{
			name: "Brevo configuration accepted",
			cfg: Config{
				Environment:  "production",
				MailProvider: "brevo",
				BrevoAPIKey:  "test-api-key",
				MailFrom:     "auth@example.com",
			},
		},
		{
			name: "unsupported provider rejected",
			cfg: Config{
				Environment:  "development",
				MailProvider: "smtp",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg.ValidateMail(); (err != nil) != tt.wantErr {
				t.Fatalf("ValidateMail() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
