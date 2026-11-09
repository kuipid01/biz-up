package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	stderrors "errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/kuipid01/bizup/internal/database/models"
	authrepository "github.com/kuipid01/bizup/internal/modules/auth/repository"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	"github.com/kuipid01/bizup/internal/platform/email"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/validator"
)

const bcryptCost = 12
const (
	emailChallengeTTL  = 10 * time.Minute
	emailChallengeSize = 6
)

type UserRepository interface {
	ByID(context.Context, uuid.UUID) (*models.User, error)
	ByEmail(context.Context, string) (*models.User, error)
	EmailExists(context.Context, string) (bool, error)
	Create(context.Context, *models.User) error
	FindOrCreateGoogle(context.Context, string, string, string, string) (*models.User, error)
}

type SessionRepository interface {
	Create(context.Context, *models.AuthSession) error
	Rotate(context.Context, string, string, time.Time) (*models.AuthSession, error)
	Revoke(context.Context, string) error
	Active(context.Context, uuid.UUID, uuid.UUID) (bool, error)
}

type EmailAccountRepository interface {
	CreateEmailChallenge(context.Context, *models.AuthEmailChallenge) error
	ValidateEmailChallenge(context.Context, uuid.UUID, string, string, time.Time) error
	VerifyEmail(context.Context, uuid.UUID, string, time.Time) error
	ResetPassword(context.Context, uuid.UUID, string, string, time.Time) error
	ChangePasswordAndRevokeSessions(context.Context, uuid.UUID, string, time.Time) error
}

type Service struct {
	users           UserRepository
	sessions        SessionRepository
	emailAccounts   EmailAccountRepository
	emailSender     email.Sender
	challengeSecret []byte
	tokens          *platformauth.Tokens
	now             func() time.Time
}

type Tokens struct {
	AccessToken      string
	RefreshToken     string
	AccessExpiresIn  int64
	RefreshExpiresIn int64
}

func New(
	users UserRepository,
	sessions SessionRepository,
	emailAccounts EmailAccountRepository,
	tokens *platformauth.Tokens,
	emailSender email.Sender,
	challengeSecret string,
) *Service {
	return &Service{
		users:           users,
		sessions:        sessions,
		emailAccounts:   emailAccounts,
		tokens:          tokens,
		emailSender:     emailSender,
		challengeSecret: []byte(challengeSecret),
		now:             time.Now,
	}
}

func (service *Service) Register(
	ctx context.Context,
	firstName, lastName, email, password string,
) (*models.User, Tokens, error) {
	firstName = strings.TrimSpace(firstName)
	lastName = strings.TrimSpace(lastName)
	if firstName == "" || len(firstName) > 100 || lastName == "" || len(lastName) > 100 {
		return nil, Tokens{}, apperrors.Invalid(fmt.Errorf("first and last name are required"))
	}
	email, err := validator.NormalizeEmail(email)
	if err != nil {
		return nil, Tokens{}, apperrors.Invalid(err)
	}
	if err := validator.ValidatePassword(password); err != nil {
		return nil, Tokens{}, apperrors.Invalid(err)
	}

	exists, err := service.users.EmailExists(ctx, email)
	if err != nil {
		return nil, Tokens{}, fmt.Errorf("check registration email: %w", err)
	}
	if exists {
		return nil, Tokens{}, apperrors.Conflict(fmt.Errorf("email already registered"))
	}

	passwordHash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return nil, Tokens{}, fmt.Errorf("hash password: %w", err)
	}

	user := &models.User{
		FirstName:    firstName,
		LastName:     lastName,
		Email:        email,
		PasswordHash: stringPointer(string(passwordHash)),
	}
	if err := service.users.Create(ctx, user); err != nil {
		return nil, Tokens{}, err
	}
	if err := service.sendEmailChallenge(ctx, user, "verify_email"); err != nil {
		return nil, Tokens{}, err
	}
	return user, Tokens{}, nil
}

func (service *Service) Login(
	ctx context.Context,
	email, password string,
) (*models.User, Tokens, error) {
	// 1. Log Input
	fmt.Printf("[Login] Input -> email: %q, password length: %d\n", email, len(password))

	// Step 1: Normalize and Validate
	normalizedEmail, err := validator.NormalizeEmail(email)
	if err != nil || len(password) == 0 || len(password) > 72 {
		fmt.Printf("[Login] Step 1 Failed -> validation error: %v (or invalid password length)\n", err)
		return nil, Tokens{}, invalidCredentials()
	}
	fmt.Printf("[Login] Step 1 Success -> normalized email: %q\n", normalizedEmail)

	// Step 2: Find User by Email
	user, err := service.users.ByEmail(ctx, normalizedEmail)
	if err != nil {
		var appErr *apperrors.Error
		if stderrors.As(err, &appErr) && appErr.Kind == apperrors.KindNotFound {
			fmt.Println("[Login] Step 2 -> user not found, returning invalid credentials")
			return nil, Tokens{}, invalidCredentials()
		}
		fmt.Printf("[Login] Step 2 Failed -> error finding account: %v\n", err)
		return nil, Tokens{}, fmt.Errorf("find login account: %w", err)
	}
	fmt.Println("[Login] Step 2 Success -> user found in database")

	// Step 3: Verify Password Hash
	if user.PasswordHash == nil ||
		bcrypt.CompareHashAndPassword([]byte(*user.PasswordHash), []byte(password)) != nil {
		fmt.Println("[Login] Step 3 Failed -> password verification failed")
		return nil, Tokens{}, invalidCredentials()
	}
	fmt.Println("[Login] Step 3 Success -> password verified")

	// Step 4: Check Email Verification
	if user.EmailVerifiedAt == nil {
		fmt.Println("[Login] Step 4 Failed -> email verification required")
		return nil, Tokens{}, apperrors.Forbidden(fmt.Errorf("email verification is required"))
	}
	fmt.Println("[Login] Step 4 Success -> email is verified")

	// Step 5: Create Session / Tokens
	tokenSet, err := service.createSession(ctx, user)
	if err != nil {
		fmt.Printf("[Login] Step 5 Failed -> session creation error: %v\n", err)
		return nil, Tokens{}, err
	}
	fmt.Println("[Login] Step 5 Success -> session created")

	// 2. Log Response
	fmt.Printf("[Login] Response Success -> user logged in successfully (User ID: %v)\n", user.ID) // Adjust field if your user ID field differs (e.g., user.ID)

	return user, tokenSet, nil
}

func (service *Service) RequestEmailVerification(ctx context.Context, emailAddress string) error {
	user, err := service.findUserByEmail(ctx, emailAddress)
	if err != nil {
		if isNotFound(err) {
			return nil
		}
		return err
	}
	if user.EmailVerifiedAt != nil {
		return nil
	}
	return service.sendEmailChallenge(ctx, user, "verify_email")
}

func (service *Service) VerifyEmail(
	ctx context.Context,
	emailAddress, code string,
) (*models.User, error) {
	fmt.Println("we got into the function ")
	user, err := service.findUserByEmail(ctx, emailAddress)
	if err != nil {
		if isNotFound(err) {
			return nil, apperrors.Invalid(fmt.Errorf("verification code is invalid or expired"))
		}
		return nil, err
	}
	if user.EmailVerifiedAt == nil {
		if !validEmailCode(code) {
			fmt.Println("HEY MAYBE HERE")
			return nil, apperrors.Invalid(fmt.Errorf("verification code is invalid or expired"))
		}
		if err := service.emailAccounts.VerifyEmail(
			ctx, user.ID, service.hashChallenge(user.ID, "verify_email", code), service.now(),
		); err != nil {
			fmt.Println("HEY MAYBE HERE 3")
			return nil, invalidEmailChallenge(err)
		}
	} else {
		fmt.Println("HEY MAYBE HERE 4")
		return nil, apperrors.Invalid(fmt.Errorf("verification code is invalid or expired"))
	}
	user, err = service.users.ByID(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("load verified account: %w", err)
	}
	return user, nil
}

func (service *Service) RequestPasswordReset(ctx context.Context, emailAddress string) error {
	user, err := service.findUserByEmail(ctx, emailAddress)
	if err != nil {
		if isNotFound(err) {
			return nil
		}
		return err
	}
	if user.EmailVerifiedAt == nil {
		return nil
	}
	return service.sendEmailChallenge(ctx, user, "reset_password")
}

func (service *Service) ResetPassword(
	ctx context.Context,
	emailAddress, code, newPassword string,
) error {
	if err := validator.ValidatePassword(newPassword); err != nil {
		return apperrors.Invalid(err)
	}
	if !validEmailCode(code) {
		return apperrors.Invalid(fmt.Errorf("reset code is invalid or expired"))
	}
	user, err := service.findUserByEmail(ctx, emailAddress)
	if err != nil {
		if isNotFound(err) {
			return apperrors.Invalid(fmt.Errorf("reset code is invalid or expired"))
		}
		return err
	}
	if user.EmailVerifiedAt == nil {
		return apperrors.Invalid(fmt.Errorf("reset code is invalid or expired"))
	}
	codeHash := service.hashChallenge(user.ID, "reset_password", code)
	if err := service.emailAccounts.ValidateEmailChallenge(
		ctx, user.ID, "reset_password", codeHash, service.now(),
	); err != nil {
		return invalidEmailChallenge(err)
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := service.emailAccounts.ResetPassword(
		ctx,
		user.ID,
		codeHash,
		string(passwordHash),
		service.now(),
	); err != nil {
		return invalidEmailChallenge(err)
	}
	return nil
}

func (service *Service) ChangePassword(
	ctx context.Context,
	userID uuid.UUID,
	currentPassword, newPassword string,
) error {
	user, err := service.users.ByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("find account for password change: %w", err)
	}
	if user.PasswordHash == nil ||
		bcrypt.CompareHashAndPassword([]byte(*user.PasswordHash), []byte(currentPassword)) != nil {
		return apperrors.Unauthenticated(fmt.Errorf("current password is incorrect"))
	}
	if err := validator.ValidatePassword(newPassword); err != nil {
		return apperrors.Invalid(err)
	}
	if bcrypt.CompareHashAndPassword([]byte(*user.PasswordHash), []byte(newPassword)) == nil {
		return apperrors.Invalid(fmt.Errorf("new password must be different from the current password"))
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := service.emailAccounts.ChangePasswordAndRevokeSessions(
		ctx, userID, string(passwordHash), service.now(),
	); err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	return nil
}

func (service *Service) GoogleLogin(
	ctx context.Context,
	email, subject, firstName, lastName string,
) (*models.User, Tokens, error) {
	email, err := validator.NormalizeEmail(email)
	if err != nil || strings.TrimSpace(subject) == "" || len(subject) > 255 {
		return nil, Tokens{}, apperrors.Unauthenticated(fmt.Errorf("invalid Google account"))
	}
	user, err := service.users.FindOrCreateGoogle(ctx, email, subject, firstName, lastName)
	if err != nil {
		return nil, Tokens{}, fmt.Errorf("resolve Google account: %w", err)
	}
	tokens, err := service.createSession(ctx, user)
	if err != nil {
		return nil, Tokens{}, err
	}
	return user, tokens, nil
}

func (service *Service) Refresh(ctx context.Context, refreshToken string) (*models.User, Tokens, error) {
	if strings.TrimSpace(refreshToken) == "" || len(refreshToken) > 128 {
		return nil, Tokens{}, invalidCredentials()
	}

	rawRefreshToken, err := platformauth.NewRefreshToken()
	if err != nil {
		return nil, Tokens{}, err
	}
	refreshHash := platformauth.HashRefreshToken(rawRefreshToken)
	expiresAt := service.now().Add(platformauth.RefreshTokenTTL)
	session, err := service.sessions.Rotate(
		ctx,
		platformauth.HashRefreshToken(refreshToken),
		refreshHash,
		expiresAt,
	)
	if err != nil {
		if stderrors.Is(err, authrepository.ErrInvalidSession) {
			return nil, Tokens{}, invalidCredentials()
		}
		return nil, Tokens{}, fmt.Errorf("rotate refresh token: %w", err)
	}

	user, err := service.users.ByID(ctx, session.UserID)
	if err != nil {
		_ = service.sessions.Revoke(ctx, refreshHash)
		return nil, Tokens{}, invalidCredentials()
	}
	accessToken, err := service.tokens.IssueAccess(user.ID, session.ID)
	if err != nil {
		return nil, Tokens{}, fmt.Errorf("issue access token: %w", err)
	}
	return user, Tokens{
		AccessToken:      accessToken,
		RefreshToken:     rawRefreshToken,
		AccessExpiresIn:  int64(platformauth.AccessTokenTTL.Seconds()),
		RefreshExpiresIn: int64(platformauth.RefreshTokenTTL.Seconds()),
	}, nil
}

func (service *Service) Logout(ctx context.Context, refreshToken string) error {
	if strings.TrimSpace(refreshToken) == "" || len(refreshToken) > 128 {
		return invalidCredentials()
	}
	if err := service.sessions.Revoke(ctx, platformauth.HashRefreshToken(refreshToken)); err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

func (service *Service) Authenticate(ctx context.Context, rawAccessToken string) (uuid.UUID, error) {
	claims, err := service.tokens.ParseAccess(rawAccessToken)
	if err != nil {
		return uuid.Nil, invalidCredentials()
	}
	active, err := service.sessions.Active(ctx, claims.SessionID, claims.UserID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("check access session: %w", err)
	}
	if !active {
		return uuid.Nil, invalidCredentials()
	}
	if _, err := service.users.ByID(ctx, claims.UserID); err != nil {
		return uuid.Nil, invalidCredentials()
	}
	return claims.UserID, nil
}

func (service *Service) createSession(ctx context.Context, user *models.User) (Tokens, error) {
	sessionID := uuid.New()
	rawRefreshToken, err := platformauth.NewRefreshToken()
	if err != nil {
		return Tokens{}, err
	}
	accessToken, err := service.tokens.IssueAccess(user.ID, sessionID)
	if err != nil {
		return Tokens{}, fmt.Errorf("issue access token: %w", err)
	}
	if err := service.sessions.Create(ctx, &models.AuthSession{
		ID:               sessionID,
		UserID:           user.ID,
		RefreshTokenHash: platformauth.HashRefreshToken(rawRefreshToken),
		ExpiresAt:        service.now().Add(platformauth.RefreshTokenTTL),
	}); err != nil {
		return Tokens{}, fmt.Errorf("create login session: %w", err)
	}
	return Tokens{
		AccessToken:      accessToken,
		RefreshToken:     rawRefreshToken,
		AccessExpiresIn:  int64(platformauth.AccessTokenTTL.Seconds()),
		RefreshExpiresIn: int64(platformauth.RefreshTokenTTL.Seconds()),
	}, nil
}

func invalidCredentials() error {
	return apperrors.UnauthenticatedWithPublicMessage(
		fmt.Errorf("email or password is incorrect"),
		"email or password is incorrect",
	)
}

func (service *Service) findUserByEmail(
	ctx context.Context,
	emailAddress string,
) (*models.User, error) {
	emailAddress, err := validator.NormalizeEmail(emailAddress)
	if err != nil {
		return nil, apperrors.Invalid(err)
	}
	user, err := service.users.ByEmail(ctx, emailAddress)
	if err != nil {
		var appErr *apperrors.Error
		if stderrors.As(err, &appErr) && appErr.Kind == apperrors.KindNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("user not found"))
		}
		return nil, fmt.Errorf("find account by email: %w", err)
	}
	return user, nil
}

func (service *Service) sendEmailChallenge(
	ctx context.Context,
	user *models.User,
	purpose string,
) error {
	code, err := newEmailCode()
	if err != nil {
		return fmt.Errorf("generate email challenge: %w", err)
	}
	now := service.now()
	challenge := &models.AuthEmailChallenge{
		UserID:    user.ID,
		Purpose:   purpose,
		CodeHash:  service.hashChallenge(user.ID, purpose, code),
		ExpiresAt: now.Add(emailChallengeTTL),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := service.emailAccounts.CreateEmailChallenge(ctx, challenge); err != nil {
		if stderrors.Is(err, authrepository.ErrChallengeRateLimited) {
			return nil
		}
		return fmt.Errorf("save email challenge: %w", err)
	}

	subject := "Verify your BizUp email"
	action := "verify your email address"
	if purpose == "reset_password" {
		subject = "Reset your BizUp password"
		action = "reset your password"
	}
	message := email.Message{
		To:      user.Email,
		Subject: subject,
		Text: fmt.Sprintf(
			"Use this code to %s: %s\n\nThis code expires in %d minutes. If you did not request this, you can ignore this email.",
			action, code, int(emailChallengeTTL.Minutes()),
		),
	}
	if err := email.ValidateMessage(message); err != nil {
		return fmt.Errorf("prepare account email: %w", err)
	}
	if err := service.emailSender.Send(ctx, message); err != nil {
		return fmt.Errorf("send account email: %w", err)
	}
	return nil
}

func (service *Service) hashChallenge(userID uuid.UUID, purpose, code string) string {
	mac := hmac.New(sha256.New, service.challengeSecret)
	_, _ = fmt.Fprintf(mac, "%s:%s:%s", userID, purpose, code)
	return hex.EncodeToString(mac.Sum(nil))
}

func newEmailCode() (string, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", value.Int64()), nil
}

func validEmailCode(code string) bool {
	if len(code) != emailChallengeSize {
		return false
	}
	for _, character := range code {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func invalidEmailChallenge(err error) error {
	if stderrors.Is(err, authrepository.ErrInvalidEmailChallenge) {
		return apperrors.Invalid(fmt.Errorf("code is invalid or expired"))
	}
	return fmt.Errorf("complete email challenge: %w", err)
}

func isNotFound(err error) bool {
	var appErr *apperrors.Error
	return stderrors.As(err, &appErr) && appErr.Kind == apperrors.KindNotFound
}

func stringPointer(value string) *string {
	return &value
}
