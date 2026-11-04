package auth

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAccessTokenRoundTrip(t *testing.T) {
	manager, err := NewTokens([]byte(strings.Repeat("s", 32)))
	if err != nil {
		t.Fatal(err)
	}
	userID := uuid.New()
	sessionID := uuid.New()
	raw, err := manager.IssueAccess(userID, sessionID)
	if err != nil {
		t.Fatal(err)
	}

	claims, err := manager.ParseAccess(raw)
	if err != nil {
		t.Fatal(err)
	}
	if claims.UserID != userID || claims.SessionID != sessionID {
		t.Fatalf("claims = (%s, %s), want (%s, %s)",
			claims.UserID, claims.SessionID, userID, sessionID)
	}
}

func TestAccessTokenRejectsDifferentKey(t *testing.T) {
	issuer, err := NewTokens([]byte(strings.Repeat("a", 32)))
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewTokens([]byte(strings.Repeat("b", 32)))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := issuer.IssueAccess(uuid.New(), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.ParseAccess(raw); err == nil {
		t.Fatal("ParseAccess accepted a token signed with another key")
	}
}

func TestRefreshTokenIsOpaqueAndHashable(t *testing.T) {
	first, err := NewRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("generated duplicate refresh tokens")
	}
	if HashRefreshToken(first) == first || HashRefreshToken(first) == HashRefreshToken(second) {
		t.Fatal("refresh token hash is not a one-way distinct digest")
	}
}
