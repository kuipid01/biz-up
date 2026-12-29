package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/kuipid01/bizup/internal/database/models"
	authrepository "github.com/kuipid01/bizup/internal/modules/auth/repository"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

const maxFakeEmailChallengeAttempts = 5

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

func (repository *fakeUsers) ClaimStub(
	_ context.Context,
	id uuid.UUID,
	passwordHash, firstName, lastName string,
) (*models.User, error) {
	user, ok := repository.byID[id]
	if !ok {
		return nil, apperrors.NotFound(errors.New("user not found"))
	}
	if user.PasswordHash != nil || user.GoogleSubject != nil {
		return nil, apperrors.Conflict(errors.New("email already registered"))
	}
	user.PasswordHash = &passwordHash
	user.FirstName = firstName
	user.LastName = lastName
	return user, nil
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

type fakeEmailAccounts struct {
	users      *fakeUsers
	sessions   *fakeSessions
	challenges map[string]*models.AuthEmailChallenge
}

func newFakeEmailAccounts(users *fakeUsers, sessions *fakeSessions) *fakeEmailAccounts {
	return &fakeEmailAccounts{
		users:      users,
		sessions:   sessions,
		challenges: make(map[string]*models.AuthEmailChallenge),
	}
}

func (repository *fakeEmailAccounts) CreateEmailChallenge(
	_ context.Context,
	challenge *models.AuthEmailChallenge,
) error {
	key := challenge.UserID.String() + ":" + challenge.Purpose
	if previous := repository.challenges[key]; previous != nil &&
		previous.ConsumedAt == nil &&
		challenge.CreatedAt.Sub(previous.CreatedAt) < time.Minute {
		return authrepository.ErrChallengeRateLimited
	}
	copy := *challenge
	repository.challenges[key] = &copy
	return nil
}

func (repository *fakeEmailAccounts) VerifyEmail(
	_ context.Context,
	userID uuid.UUID,
	codeHash string,
	now time.Time,
) error {
	return repository.consume(userID, "verify_email", codeHash, now, func() {
		repository.users.byID[userID].EmailVerifiedAt = &now
	})
}

func (repository *fakeEmailAccounts) ValidateEmailChallenge(
	_ context.Context,
	userID uuid.UUID,
	purpose, codeHash string,
	now time.Time,
) error {
	challenge := repository.challenges[userID.String()+":"+purpose]
	if challenge == nil || challenge.ConsumedAt != nil ||
		!challenge.ExpiresAt.After(now) ||
		challenge.Attempts >= maxFakeEmailChallengeAttempts {
		return authrepository.ErrInvalidEmailChallenge
	}
	if challenge.CodeHash != codeHash {
		challenge.Attempts++
		return authrepository.ErrInvalidEmailChallenge
	}
	return nil
}

func (repository *fakeEmailAccounts) ResetPassword(
	_ context.Context,
	userID uuid.UUID,
	codeHash, passwordHash string,
	now time.Time,
) error {
	return repository.consume(userID, "reset_password", codeHash, now, func() {
		repository.users.byID[userID].PasswordHash = &passwordHash
		repository.revokeSessions(userID, now)
	})
}

func (repository *fakeEmailAccounts) ChangePasswordAndRevokeSessions(
	_ context.Context,
	userID uuid.UUID,
	passwordHash string,
	now time.Time,
) error {
	repository.users.byID[userID].PasswordHash = &passwordHash
	repository.revokeSessions(userID, now)
	return nil
}

func (repository *fakeEmailAccounts) consume(
	userID uuid.UUID,
	purpose, codeHash string,
	now time.Time,
	complete func(),
) error {
	challenge := repository.challenges[userID.String()+":"+purpose]
	if challenge == nil || challenge.ConsumedAt != nil ||
		!challenge.ExpiresAt.After(now) ||
		challenge.Attempts >= maxFakeEmailChallengeAttempts ||
		challenge.CodeHash != codeHash {
		if challenge != nil && challenge.CodeHash != codeHash {
			challenge.Attempts++
		}
		return authrepository.ErrInvalidEmailChallenge
	}
	complete()
	challenge.ConsumedAt = &now
	return nil
}

func (repository *fakeEmailAccounts) revokeSessions(userID uuid.UUID, now time.Time) {
	for id, session := range repository.sessions.sessions {
		if session.UserID != userID || session.RevokedAt != nil {
			continue
		}
		session.RevokedAt = &now
		delete(repository.sessions.byHash, session.RefreshTokenHash)
		repository.sessions.sessions[id] = session
	}
}

type fakeEmailSender struct {
	messages []email.Message
}

func (sender *fakeEmailSender) Send(_ context.Context, message email.Message) error {
	sender.messages = append(sender.messages, message)
	return nil
}

func newTestService(t *testing.T, users *fakeUsers, sessions *fakeSessions) *Service {
	t.Helper()
	tokens, err := platformauth.NewTokens([]byte("test-secret-must-be-at-least-32-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	return New(
		users,
		sessions,
		newFakeEmailAccounts(users, sessions),
		tokens,
		&fakeEmailSender{},
		"test-secret-must-be-at-least-32-bytes",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		"test",
	)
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

	if initial.AccessToken != "" || len(sessions.sessions) != 0 {
		t.Fatal("registration issued an authenticated session before email verification")
	}
	sender := service.emailSender.(*fakeEmailSender)
	if len(sender.messages) == 0 {
		t.Fatal("auth verification email was not handed to the mail sender")
	}
	code := codeFromMessage(t, sender.messages[0])
	user, err = service.VerifyEmail(ctx, user.Email, code)
	if err != nil {
		t.Fatalf("VerifyEmail() = (%v, %v)", user, err)
	}
	if user.EmailVerifiedAt == nil {
		t.Fatal("email verification did not set the verification timestamp")
	}
	_, initial, err = service.Login(ctx, user.Email, "StrongPassword123")
	if err != nil {
		t.Fatal("verified account could not log in:", err)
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
	now := time.Now()
	user := &models.User{
		ID: uuid.New(), Email: "jane@example.com", PasswordHash: &hashString, EmailVerifiedAt: &now,
	}
	users.byEmail[user.Email] = user
	users.byID[user.ID] = user
	service := newTestService(t, users, newFakeSessions())

	_, _, err = service.Login(context.Background(), "jane@example.com", "WrongPassword123")
	if status, ok := apperrors.HTTPStatus(err); !ok || status != 401 {
		t.Fatalf("wrong password status = (%d, %v), want 401", status, ok)
	}
}

func TestLoginExplainsEmailVerificationRequirement(t *testing.T) {
	users := newFakeUsers()
	hash, err := bcrypt.GenerateFromPassword([]byte("CorrectPassword123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	hashString := string(hash)
	user := &models.User{
		ID: uuid.New(), Email: "jane@example.com", PasswordHash: &hashString,
	}
	users.byEmail[user.Email] = user
	users.byID[user.ID] = user
	service := newTestService(t, users, newFakeSessions())

	_, _, err = service.Login(context.Background(), user.Email, "CorrectPassword123")
	if status, ok := apperrors.HTTPStatus(err); !ok || status != 403 {
		t.Fatalf("unverified account status = (%d, %v), want 403", status, ok)
	}
	if code := apperrors.ErrorCode(err); code != "email_verification_required" {
		t.Fatalf("unverified account code = %q, want email_verification_required", code)
	}
	if message := apperrors.ErrorPublicMessage(err); message != "Please verify your email address before signing in." {
		t.Fatalf("unverified account message = %q", message)
	}
}

func TestPasswordResetAndChangeRevokeSessions(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	sessions := newFakeSessions()
	service := newTestService(t, users, sessions)
	user, _, err := service.Register(ctx, "Jane", "Doe", "jane@example.com", "StrongPassword123")
	if err != nil {
		t.Fatal(err)
	}
	sender := service.emailSender.(*fakeEmailSender)
	if _, err := service.VerifyEmail(ctx, user.Email, codeFromMessage(t, sender.messages[0])); err != nil {
		t.Fatal(err)
	}
	_, loginTokens, err := service.Login(ctx, user.Email, "StrongPassword123")
	if err != nil {
		t.Fatal(err)
	}

	if err := service.RequestPasswordReset(ctx, user.Email); err != nil {
		t.Fatal(err)
	}
	resetCode := codeFromMessage(t, sender.messages[1])
	wrongCode := "0" + resetCode[1:]
	if wrongCode == resetCode {
		wrongCode = "1" + resetCode[1:]
	}
	if err := service.ResetPassword(ctx, user.Email, wrongCode, "ChangedPassword456"); err == nil {
		t.Fatal("incorrect reset code was accepted")
	}
	if err := service.ResetPassword(ctx, user.Email, resetCode, "ChangedPassword456"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, loginTokens.AccessToken); err == nil {
		t.Fatal("password reset did not revoke the active session")
	}
	if _, _, err := service.Login(ctx, user.Email, "StrongPassword123"); err == nil {
		t.Fatal("old password still worked after reset")
	}
	_, changedTokens, err := service.Login(ctx, user.Email, "ChangedPassword456")
	if err != nil {
		t.Fatal("new password did not work after reset:", err)
	}

	if err := service.ChangePassword(
		ctx, user.ID, "ChangedPassword456", "AnotherPassword789",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, changedTokens.AccessToken); err == nil {
		t.Fatal("password change did not revoke the active session")
	}
	if _, _, err := service.Login(ctx, user.Email, "AnotherPassword789"); err != nil {
		t.Fatal("new password did not work after password change:", err)
	}
}

func TestRegisterClaimsInvitedStub(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	stub := &models.User{
		ID: uuid.New(), Email: "invited@example.com",
		FirstName: "Invited", LastName: "Member",
	}
	users.byEmail[stub.Email] = stub
	users.byID[stub.ID] = stub
	service := newTestService(t, users, newFakeSessions())

	claimed, tokens, err := service.Register(
		ctx, "Real", "Person", "invited@example.com", "StrongPassword123",
	)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != stub.ID {
		t.Fatal("claim created a second identity instead of completing the invited stub")
	}
	if claimed.PasswordHash == nil || claimed.EmailVerifiedAt != nil {
		t.Fatal("claim must set a password and still require the email challenge")
	}
	if tokens.AccessToken != "" {
		t.Fatal("claim issued a session before the email challenge")
	}
}

func TestUnverifiedAccountCannotLogIn(t *testing.T) {
	users := newFakeUsers()
	sessions := newFakeSessions()
	service := newTestService(t, users, sessions)
	if _, _, err := service.Register(
		context.Background(), "Jane", "Doe", "jane@example.com", "StrongPassword123",
	); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Login(context.Background(), "jane@example.com", "StrongPassword123"); err == nil {
		t.Fatal("unverified account was allowed to log in")
	}
}

func TestEmailVerificationChallengeLimitsGuesses(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	sessions := newFakeSessions()
	service := newTestService(t, users, sessions)
	user, _, err := service.Register(ctx, "Jane", "Doe", "jane@example.com", "StrongPassword123")
	if err != nil {
		t.Fatal(err)
	}

	sender := service.emailSender.(*fakeEmailSender)
	code := codeFromMessage(t, sender.messages[0])
	wrongCode := "0" + code[1:]
	if wrongCode == code {
		wrongCode = "1" + code[1:]
	}
	for range maxFakeEmailChallengeAttempts {
		if _, err := service.VerifyEmail(ctx, user.Email, wrongCode); err == nil {
			t.Fatal("incorrect email verification code was accepted")
		}
	}
	if _, err := service.VerifyEmail(ctx, user.Email, code); err == nil {
		t.Fatal("email challenge was accepted after too many guesses")
	}
}

func codeFromMessage(t *testing.T, message email.Message) string {
	t.Helper()
	match := regexp.MustCompile(`\b([0-9]{6})\b`).FindStringSubmatch(message.Text)
	if len(match) != 2 {
		t.Fatalf("email did not contain a six-digit code: %q", message.Text)
	}
	return match[1]
}

func TestGoogleOnlyAccountPasswordLoginExplainsGoogle(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	subject := "google-subject-1"
	verified := time.Now()
	user := &models.User{
		ID: uuid.New(), Email: "google@example.com", GoogleSubject: &subject,
		EmailVerifiedAt: &verified,
	}
	users.byEmail[user.Email] = user
	users.byID[user.ID] = user
	service := newTestService(t, users, newFakeSessions())

	_, _, err := service.Login(ctx, "google@example.com", "AnyPassword123")
	if status, ok := apperrors.HTTPStatus(err); !ok || status != 401 {
		t.Fatalf("google-only login status = (%d, %v), want 401", status, ok)
	}
	var appErr *apperrors.Error
	if !errors.As(err, &appErr) || appErr.PublicCode != "google_sign_in_required" {
		t.Fatalf("google-only login error = %+v, want code google_sign_in_required", appErr)
	}

	// The reset flow adds a password to the same identity, so both channels work.
	sender := service.emailSender.(*fakeEmailSender)
	if err := service.RequestPasswordReset(ctx, user.Email); err != nil {
		t.Fatal(err)
	}
	if err := service.ResetPassword(
		ctx, user.Email, codeFromMessage(t, sender.messages[0]), "AddedPassword123",
	); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Login(ctx, user.Email, "AddedPassword123"); err != nil {
		t.Fatalf("password login after reset on a Google account: %v", err)
	}
}

func TestRegisterOnGoogleAccountPointsToGoogle(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	subject := "google-subject-2"
	user := &models.User{
		ID: uuid.New(), Email: "google@example.com", GoogleSubject: &subject,
	}
	users.byEmail[user.Email] = user
	users.byID[user.ID] = user
	service := newTestService(t, users, newFakeSessions())

	_, _, err := service.Register(ctx, "Jane", "Doe", "google@example.com", "StrongPassword123")
	if status, ok := apperrors.HTTPStatus(err); !ok || status != 409 {
		t.Fatalf("register over Google account status = (%d, %v), want 409", status, ok)
	}
	var appErr *apperrors.Error
	if !errors.As(err, &appErr) || appErr.PublicCode != "google_account_exists" {
		t.Fatalf("register over Google account error = %+v, want code google_account_exists", appErr)
	}
	if len(users.byID) != 1 {
		t.Fatalf("register over Google account created %d identities, want 1", len(users.byID))
	}
}

func TestGoogleLoginLinksExistingPasswordAccount(t *testing.T) {
	ctx := context.Background()
	users := newFakeUsers()
	service := newTestService(t, users, newFakeSessions())
	registered, _, err := service.Register(
		ctx, "Jane", "Doe", "jane@example.com", "StrongPassword123",
	)
	if err != nil {
		t.Fatal(err)
	}
	sender := service.emailSender.(*fakeEmailSender)
	if _, err := service.VerifyEmail(ctx, registered.Email, codeFromMessage(t, sender.messages[0])); err != nil {
		t.Fatal(err)
	}

	linked, _, err := service.GoogleLogin(ctx, "jane@example.com", "google-subject-3", "Jane", "Doe")
	if err != nil {
		t.Fatalf("Google login on a password account: %v", err)
	}
	if linked.ID != registered.ID {
		t.Fatal("Google login created a second identity instead of linking the existing account")
	}
	if linked.GoogleSubject == nil || *linked.GoogleSubject != "google-subject-3" {
		t.Fatal("Google login did not attach the Google subject")
	}
	if _, _, err := service.Login(ctx, "jane@example.com", "StrongPassword123"); err != nil {
		t.Fatalf("password login after linking Google: %v", err)
	}
}
