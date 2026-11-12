package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/oauth2"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database/models"
	authservice "github.com/kuipid01/bizup/internal/modules/auth/service"
	"github.com/kuipid01/bizup/internal/server/middleware"
)

type testGoogleVerifier struct {
	identity *GoogleIdentity
	err      error
}

func (verifier testGoogleVerifier) Verify(context.Context, string) (*GoogleIdentity, error) {
	return verifier.identity, verifier.err
}

type testGoogleAuth struct {
	email, subject, firstName, lastName string
}

func (auth *testGoogleAuth) GoogleLogin(
	_ context.Context,
	email, subject, firstName, lastName string,
) (*models.User, authservice.Tokens, error) {
	auth.email = email
	auth.subject = subject
	auth.firstName = firstName
	auth.lastName = lastName
	return &models.User{
			ID:        uuid.New(),
			FirstName: firstName,
			LastName:  lastName,
			Email:     email,
		}, authservice.Tokens{
			AccessToken:      "access-token",
			RefreshToken:     "refresh-token",
			AccessExpiresIn:  900,
			RefreshExpiresIn: 2592000,
		}, nil
}

func TestGoogleStartUsesStatePKCEAndNonce(t *testing.T) {
	handler := NewGoogleHandler(&testGoogleAuth{}, &config.Config{
		GoogleClientID:     "client-id",
		GoogleClientSecret: "client-secret",
		GoogleRedirectURL:  "http://localhost:8080/api/v1/auth/google/callback",
	}, []string{"http://localhost:3000"})
	app := newGoogleTestApp()
	app.Get("/api/v1/auth/google", handler.Start)

	req, err := http.NewRequest(http.MethodGet, "/api/v1/auth/google", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusSeeOther {
		t.Fatalf("status = %d, want redirect", resp.StatusCode)
	}

	location, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	query := location.Query()
	if query.Get("client_id") != "client-id" ||
		query.Get("code_challenge_method") != "S256" ||
		query.Get("code_challenge") == "" ||
		query.Get("nonce") == "" ||
		query.Get("state") == "" {
		t.Fatalf("Google auth URL lacks required OAuth protections: %s", location.Redacted())
	}

	for _, cookie := range resp.Cookies() {
		if !cookie.HttpOnly || cookie.Path != googleCallbackPath {
			t.Errorf("OAuth cookie lacks HttpOnly/callback path: %+v", cookie)
		}
	}
	if len(resp.Cookies()) != 3 {
		t.Fatalf("OAuth cookies = %d, want state, PKCE verifier, and nonce", len(resp.Cookies()))
	}
}

func TestGoogleCallbackVerifiesStateAndVerifiedEmail(t *testing.T) {
	var tokenExchangeCount int
	tokenServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		tokenExchangeCount++
		if request.Method != http.MethodPost {
			t.Errorf("token exchange method = %s, want POST", request.Method)
		}
		if err := request.ParseForm(); err != nil {
			t.Error(err)
		}
		if request.Form.Get("code_verifier") == "" {
			t.Error("token exchange omitted PKCE verifier")
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"access_token":"provider-token","token_type":"Bearer","id_token":"signed-google-id-token"}`)
	}))
	defer tokenServer.Close()

	auth := &testGoogleAuth{}
	handler := NewGoogleHandler(auth, &config.Config{
		Environment:        "development",
		GoogleClientID:     "client-id",
		GoogleClientSecret: "client-secret",
		GoogleRedirectURL:  "http://localhost:8080/api/v1/auth/google/callback",
	}, []string{"http://localhost:3000"})
	handler.oauth.Endpoint = oauth2.Endpoint{
		AuthURL:  "http://localhost/google-authorize",
		TokenURL: tokenServer.URL,
	}
	handler.verifier = testGoogleVerifier{identity: &GoogleIdentity{
		Subject:       "google-subject",
		Email:         "Person@Example.com",
		EmailVerified: true,
		GivenName:     "Person",
		FamilyName:    "Example",
		Nonce:         "valid-nonce",
	}}

	app := newGoogleTestApp()
	app.Get("/api/v1/auth/google/callback", handler.Callback)
	requestURL := "/api/v1/auth/google/callback?state=correct&code=authorization-code"
	req, err := http.NewRequest(http.MethodGet, requestURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: googleStateCookie, Value: "correct"})
	req.AddCookie(&http.Cookie{Name: googleVerifierCookie, Value: oauth2.GenerateVerifier()})
	req.AddCookie(&http.Cookie{Name: googleNonceCookie, Value: "valid-nonce"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("callback status = %d, body = %s", resp.StatusCode, body)
	}
	if auth.email != "Person@Example.com" || auth.subject != "google-subject" ||
		auth.firstName != "Person" || auth.lastName != "Example" {
		t.Fatalf("Google claims passed to auth service incorrectly: %+v", auth)
	}
	var response map[string]any
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}

	wrongState, err := http.NewRequest(
		http.MethodGet,
		"/api/v1/auth/google/callback?state=wrong&code=authorization-code",
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	wrongState.AddCookie(&http.Cookie{Name: googleStateCookie, Value: "correct"})
	wrongState.AddCookie(&http.Cookie{Name: googleVerifierCookie, Value: oauth2.GenerateVerifier()})
	wrongState.AddCookie(&http.Cookie{Name: googleNonceCookie, Value: "valid-nonce"})
	resp, err = app.Test(wrongState)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("wrong state status = %d, want 401", resp.StatusCode)
	}
	if tokenExchangeCount != 1 {
		t.Fatalf("token exchanges = %d, want 1 (wrong state must not exchange code)", tokenExchangeCount)
	}
}

func TestGoogleCallbackRejectsUnverifiedEmail(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"access_token":"provider-token","token_type":"Bearer","id_token":"signed-google-id-token"}`)
	}))
	defer tokenServer.Close()

	auth := &testGoogleAuth{}
	handler := NewGoogleHandler(auth, &config.Config{
		GoogleClientID:     "client-id",
		GoogleClientSecret: "client-secret",
		GoogleRedirectURL:  "http://localhost:8080/api/v1/auth/google/callback",
	}, []string{"http://localhost:3000"})
	handler.oauth.Endpoint.TokenURL = tokenServer.URL
	handler.verifier = testGoogleVerifier{identity: &GoogleIdentity{
		Subject:       "google-subject",
		Email:         "person@example.com",
		EmailVerified: false,
		Nonce:         "nonce",
	}}

	app := newGoogleTestApp()
	app.Get("/api/v1/auth/google/callback", handler.Callback)
	req, err := http.NewRequest(
		http.MethodGet,
		"/api/v1/auth/google/callback?state=state&code=authorization-code",
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: googleStateCookie, Value: "state"})
	req.AddCookie(&http.Cookie{Name: googleVerifierCookie, Value: oauth2.GenerateVerifier()})
	req.AddCookie(&http.Cookie{Name: googleNonceCookie, Value: "nonce"})
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusUnauthorized || auth.email != "" {
		t.Fatalf("unverified email was accepted: status=%d auth=%+v body=%s",
			resp.StatusCode, auth, strings.TrimSpace(string(body)))
	}
}

func TestGoogleCallbackReportsProviderUnavailable(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"access_token":"provider-token","token_type":"Bearer","id_token":"signed-google-id-token"}`)
	}))
	defer tokenServer.Close()

	handler := NewGoogleHandler(&testGoogleAuth{}, &config.Config{
		GoogleClientID:     "client-id",
		GoogleClientSecret: "client-secret",
		GoogleRedirectURL:  "http://localhost:8080/api/v1/auth/google/callback",
	}, []string{"http://localhost:3000"})
	handler.oauth.Endpoint.TokenURL = tokenServer.URL
	handler.verifier = testGoogleVerifier{err: errGoogleProviderUnavailable}

	app := newGoogleTestApp()
	app.Get("/api/v1/auth/google/callback", handler.Callback)
	req, err := http.NewRequest(
		http.MethodGet,
		"/api/v1/auth/google/callback?state=state&code=authorization-code",
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: googleStateCookie, Value: "state"})
	req.AddCookie(&http.Cookie{Name: googleVerifierCookie, Value: oauth2.GenerateVerifier()})
	req.AddCookie(&http.Cookie{Name: googleNonceCookie, Value: "nonce"})
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("provider outage status = %d, want 503", resp.StatusCode)
	}
}

func newGoogleTestApp() *fiber.App {
	return fiber.New(fiber.Config{
		ErrorHandler: middleware.ErrorHandler(slog.New(slog.NewTextHandler(io.Discard, nil))),
	})
}
