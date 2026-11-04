package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/kuipid01/bizup/internal/database/models"
	authrepository "github.com/kuipid01/bizup/internal/modules/auth/repository"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type fakeUsers struct {
	byEmail map[string]*models.User
	byID    map[uuid.UUID]*models.User
}

func newFakeUsers() *fakeUsers {
	return &fakeUsers{
		byEmail: make(map[string]*models.User),
		byID:    make(map[uuid.UUID]*models.User),
	}
}

func (repository *fakeUsers) ByID(_ context.Context, id uuid.UUID) (*models.User, error) {
	user, ok := repository.byID[id]
	if !ok {
		return nil, apperrors.NotFound(errors.New("user not found"))
	}
	return user, nil
}

func (repository *fakeUsers) ByEmail(_ context.Context, email string) (*models.User, error) {
	user, ok := repository.byEmail[email]
	if !ok {
		return nil, apperrors.NotFound(errors.New("user not found"))
	}
	return user, nil
}

func (repository *fakeUsers) EmailExists(_ context.Context, email string) (bool, error) {
	_, exists := repository.byEmail[email]
	return exists, nil
}

func (repository *fakeUsers) Create(_ context.Context, user *models.User) error {
	if _, exists := repository.byEmail[user.Email]; exists {
		return apperrors.Conflict(errors.New("email already registered"))
	}
	user.ID = uuid.New()
	repository.byEmail[user.Email] = user
	repository.byID[user.ID] = user
	return nil
}

func (repository *fakeUsers) FindOrCreateGoogle(
	_ context.Context,
	email, subject, firstName, lastName string,
) (*models.User, error) {
	for _, user := range repository.byID {
		if user.GoogleSubject != nil && *user.GoogleSubject == subject {
			return user, nil
		}
	}
	if user, ok := repository.byEmail[email]; ok {
		user.GoogleSubject = &subject
		return user, nil
	}
	user := &models.User{
		ID:            uuid.New(),
		FirstName:     firstName,
		LastName:      lastName,
		Email:         email,
		GoogleSubject: &subject,
	}
	repository.byEmail[email] = user
	repository.byID[user.ID] = user
	return user, nil
}

type fakeSessions struct {
	sessions map[uuid.UUID]*models.AuthSession
	byHash   map[string]uuid.UUID
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{
		sessions: make(map[uuid.UUID]*models.AuthSession),
		byHash:   make(map[string]uuid.UUID),
	}
}

func (repository *fakeSessions) Create(_ context.Context, session *models.AuthSession) error {
	repository.sessions[session.ID] = session
	repository.byHash[session.RefreshTokenHash] = session.ID
	return nil
}

func (repository *fakeSessions) Rotate(
	_ context.Context,
	oldHash, newHash string,
	expiresAt time.Time,
) (*models.AuthSession, error) {
	id, ok := repository.byHash[oldHash]
	if !ok {
		return nil, authrepository.ErrInvalidSession
	}
	session := repository.sessions[id]
	if session.RevokedAt != nil || !session.ExpiresAt.After(time.Now()) {
		return nil, authrepository.ErrInvalidSession
	}
	delete(repository.byHash, oldHash)
	session.RefreshTokenHash = newHash
	session.ExpiresAt = expiresAt
	repository.byHash[newHash] = id
	return session, nil
}

func (repository *fakeSessions) Revoke(_ context.Context, hash string) error {
	if id, ok := repository.byHash[hash]; ok {
		now := time.Now()
		repository.sessions[id].RevokedAt = &now
		delete(repository.byHash, hash)
	}
	return nil
}

func (repository *fakeSessions) Active(
	_ context.Context,
	sessionID, userID uuid.UUID,
) (bool, error) {
	session, ok := repository.sessions[sessionID]
	return ok && session.UserID == userID && session.RevokedAt == nil &&
		session.ExpiresAt.After(time.Now()), nil
}

func newTestService(t *testing.T, users *fakeUsers, sessions *fakeSessions) *Service {
	t.Helper()
	tokens, err := platformauth.NewTokens([]byte("test-secret-must-be-at-least-32-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	return New(users, sessions, tokens)
}

func TestRegisterRefreshAndRevokeSession(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	sessions := newFakeSessions()
	service := newTestService(t, users, sessions)

	user, initial, err := service.Register(ctx, " John ", "Doe", " JOHN@example.com ", "StrongPassword123")
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "john@example.com" {
		t.Fatalf("stored email = %q", user.Email)
	}
	if user.PasswordHash == nil || *user.PasswordHash == "StrongPassword123" {
		t.Fatal("password was stored without hashing")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(*user.PasswordHash), []byte("StrongPassword123")); err != nil {
		t.Fatal("stored password hash does not verify:", err)
	}

	userID, err := service.Authenticate(ctx, initial.AccessToken)
	if err != nil || userID != user.ID {
		t.Fatalf("Authenticate() = (%s, %v)", userID, err)
	}

	_, rotated, err := service.Refresh(ctx, initial.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.RefreshToken == initial.RefreshToken {
		t.Fatal("refresh did not rotate the refresh token")
	}
	if _, _, err := service.Refresh(ctx, initial.RefreshToken); err == nil {
		t.Fatal("old refresh token was accepted after rotation")
	}

	if err := service.Logout(ctx, rotated.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, rotated.AccessToken); err == nil {
		t.Fatal("access token remained valid after session revocation")
	}
}

func TestLoginUsesGenericCredentialsError(t *testing.T) {
	users := newFakeUsers()
	hash, err := bcrypt.GenerateFromPassword([]byte("CorrectPassword123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	hashString := string(hash)
	user := &models.User{ID: uuid.New(), Email: "jane@example.com", PasswordHash: &hashString}
	users.byEmail[user.Email] = user
	users.byID[user.ID] = user
	service := newTestService(t, users, newFakeSessions())

	_, _, err = service.Login(context.Background(), "jane@example.com", "WrongPassword123")
	if status, ok := apperrors.HTTPStatus(err); !ok || status != 401 {
		t.Fatalf("wrong password status = (%d, %v), want 401", status, ok)
	}
}
