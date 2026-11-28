package handler

import (
	"context"
	"encoding/json"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/oauth2"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database/models"
	authservice "github.com/kuipid01/bizup/internal/modules/auth/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const (
	googleIssuer         = "https://accounts.google.com"
	googleCallbackPath   = "/api/v1/auth/google/callback"
	googleStateCookie    = "biztika_google_state"
	googleVerifierCookie = "biztika_google_pkce"
	googleNonceCookie    = "biztika_google_nonce"
	googleRedirectCookie = "biztika_google_redirect"
	googleFlowMaxAge     = 5 * time.Minute
)

var errGoogleProviderUnavailable = errors.New("Google OpenID provider unavailable")

type GoogleAuthenticator interface {
	GoogleLogin(context.Context, string, string, string, string) (*models.User, authservice.Tokens, error)
}

type GoogleIdentity struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
	Nonce         string `json:"nonce"`
}

type GoogleTokenVerifier interface {
	Verify(context.Context, string) (*GoogleIdentity, error)
}

type GoogleHandler struct {
	auth            GoogleAuthenticator
	oauth           oauth2.Config
	verifier        GoogleTokenVerifier
	secure          bool
	allowedOrigins  []string
}

func NewGoogleHandler(auth GoogleAuthenticator, cfg *config.Config, allowedOrigins []string) *GoogleHandler {
	callbackURL, _ := url.Parse(cfg.GoogleRedirectURL)
	return &GoogleHandler{
		auth: auth,
		oauth: oauth2.Config{
			ClientID:     cfg.GoogleClientID,
			ClientSecret: cfg.GoogleClientSecret,
			RedirectURL:  cfg.GoogleRedirectURL,
			Scopes:       []string{"openid", "email", "profile"},
			Endpoint: oauth2.Endpoint{
				AuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
				TokenURL: "https://oauth2.googleapis.com/token",
			},
		},
		verifier:       &googleIDTokenVerifier{clientID: cfg.GoogleClientID},
		secure:         strings.EqualFold(cfg.Environment, "production") || callbackURL.Scheme == "https",
		allowedOrigins: allowedOrigins,
	}
}

func GoogleUnavailable(fiber.Ctx) error {
	return fiber.NewError(fiber.StatusServiceUnavailable, "Google sign-in is not configured")
}

func (handler *GoogleHandler) Start(c fiber.Ctx) error {
	state, err := randomOAuthValue()
	if err != nil {
		return fmt.Errorf("create Google OAuth state: %w", err)
	}
	nonce, err := randomOAuthValue()
	if err != nil {
		return fmt.Errorf("create Google OIDC nonce: %w", err)
	}
	verifier := oauth2.GenerateVerifier()
	handler.setFlowCookie(c, googleStateCookie, state)
	handler.setFlowCookie(c, googleVerifierCookie, verifier)
	handler.setFlowCookie(c, googleNonceCookie, nonce)

	// Optional: carry a validated frontend redirect target so the callback can
	// hand tokens back to the browser instead of returning raw JSON.
	redirectTarget := strings.TrimSpace(c.Query("redirect"))
	if redirectTarget != "" && !isAllowedRedirectTarget(redirectTarget, handler.allowedOrigins) {
		redirectTarget = ""
	}
	if redirectTarget != "" {
		handler.setFlowCookie(c, googleRedirectCookie, redirectTarget)
	}

	return c.Redirect().To(handler.oauth.AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.SetAuthURLParam("prompt", "select_account"),
	))
}

func (handler *GoogleHandler) Callback(c fiber.Ctx) error {
	stateCookie := c.Cookies(googleStateCookie)
	verifier := c.Cookies(googleVerifierCookie)
	nonceCookie := c.Cookies(googleNonceCookie)
	redirectTarget := c.Cookies(googleRedirectCookie)
	handler.clearFlowCookies(c)
	handler.clearRedirectCookie(c)

	state := c.Query("state")
	if stateCookie == "" || verifier == "" || nonceCookie == "" || state == "" ||
		subtle.ConstantTimeCompare([]byte(stateCookie), []byte(state)) != 1 {
		return apperrors.Unauthenticated(fmt.Errorf("invalid Google sign-in state"))
	}
	if c.Query("error") != "" || c.Query("code") == "" {
		return apperrors.Unauthenticated(fmt.Errorf("Google sign-in was not completed"))
	}

	token, err := handler.oauth.Exchange(c.Context(), c.Query("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		if isGoogleProviderUnavailable(err) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "Google sign-in is temporarily unavailable")
		}
		return apperrors.Unauthenticated(fmt.Errorf("Google sign-in could not be verified"))
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return apperrors.Unauthenticated(fmt.Errorf("Google sign-in did not return an identity token"))
	}
	identity, err := handler.verifier.Verify(c.Context(), rawIDToken)
	if err != nil {
		if isGoogleProviderUnavailable(err) {
			return fiber.NewError(fiber.StatusServiceUnavailable, "Google sign-in is temporarily unavailable")
		}
		return apperrors.Unauthenticated(fmt.Errorf("Google identity token is invalid"))
	}

	if !identity.EmailVerified || identity.Email == "" || identity.Subject == "" ||
		subtle.ConstantTimeCompare([]byte(nonceCookie), []byte(identity.Nonce)) != 1 {
		return apperrors.Unauthenticated(fmt.Errorf("Google account must have a verified email"))
	}

	user, tokens, err := handler.auth.GoogleLogin(
		c.Context(), identity.Email, identity.Subject, identity.GivenName, identity.FamilyName,
	)
	if err != nil {
		return err
	}

	// Hand tokens back to a browser via redirect when a validated target exists.
	if redirectTarget != "" && isAllowedRedirectTarget(redirectTarget, handler.allowedOrigins) {
		response := tokenResponse(user, tokens)
		userJSON, err := json.Marshal(response.User)
		if err != nil {
			return err
		}
		location := redirectTarget +
			"#access_token=" + url.QueryEscape(response.AccessToken) +
			"&refresh_token=" + url.QueryEscape(response.RefreshToken) +
			"&token_type=" + url.QueryEscape(response.TokenType) +
			"&access_expires_in=" + url.QueryEscape(fmt.Sprintf("%d", response.AccessExpiresIn)) +
			"&refresh_expires_in=" + url.QueryEscape(fmt.Sprintf("%d", response.RefreshExpiresIn)) +
			"&user=" + url.QueryEscape(string(userJSON))
		return c.Redirect().To(location)
	}
	return c.JSON(tokenResponse(user, tokens))
}

func isGoogleProviderUnavailable(err error) bool {
	if errors.Is(err, errGoogleProviderUnavailable) {
		return true
	}
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		return retrieveErr.Response == nil ||
			retrieveErr.Response.StatusCode >= fiber.StatusInternalServerError
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	return false
}

func (handler *GoogleHandler) setFlowCookie(c fiber.Ctx, name, value string) {
	c.Cookie(&fiber.Cookie{
		Name:     name,
		Value:    value,
		Path:     googleCallbackPath,
		MaxAge:   int(googleFlowMaxAge.Seconds()),
		SameSite: "Lax",
		Secure:   handler.secure,
		HTTPOnly: true,
	})
}

func (handler *GoogleHandler) clearFlowCookies(c fiber.Ctx) {
	for _, name := range []string{googleStateCookie, googleVerifierCookie, googleNonceCookie} {
		c.Cookie(&fiber.Cookie{
			Name:     name,
			Value:    "",
			Path:     googleCallbackPath,
			MaxAge:   -1,
			SameSite: "Lax",
			Secure:   handler.secure,
			HTTPOnly: true,
		})
	}
}

func (handler *GoogleHandler) clearRedirectCookie(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name:     googleRedirectCookie,
		Value:    "",
		Path:     googleCallbackPath,
		MaxAge:   -1,
		SameSite: "Lax",
		Secure:   handler.secure,
		HTTPOnly: true,
	})
}

func isAllowedRedirectTarget(target string, allowedOrigins []string) bool {
	parsed, err := url.Parse(target)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" ||
		parsed.User != nil || parsed.Fragment != "" {
		return false
	}
	origin := parsed.Scheme + "://" + parsed.Host
	for _, allowed := range allowedOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "" {
			continue
		}
		if origin == allowed {
			return true
		}
	}
	// Allow localhost origins in development even if not explicitly listed.
	if parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" {
		return true
	}
	return false
}

func randomOAuthValue() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

type googleIDTokenVerifier struct {
	clientID string
	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
}

func (verifier *googleIDTokenVerifier) Verify(
	ctx context.Context,
	rawIDToken string,
) (*GoogleIdentity, error) {
	verifier.mu.Lock()
	if verifier.verifier == nil {
		provider, err := oidc.NewProvider(ctx, googleIssuer)
		if err != nil {
			verifier.mu.Unlock()
			return nil, fmt.Errorf("%w: %v", errGoogleProviderUnavailable, err)
		}
		verifier.verifier = provider.Verifier(&oidc.Config{ClientID: verifier.clientID})
	}
	idTokenVerifier := verifier.verifier
	verifier.mu.Unlock()

	idToken, err := idTokenVerifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, err
	}
	var identity GoogleIdentity
	if err := idToken.Claims(&identity); err != nil {
		return nil, fmt.Errorf("decode Google identity claims: %w", err)
	}
	return &identity, nil
}
