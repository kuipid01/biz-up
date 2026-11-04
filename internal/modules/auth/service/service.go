package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/kuipid01/bizup/internal/database/models"
	authrepository "github.com/kuipid01/bizup/internal/modules/auth/repository"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/validator"
)

const bcryptCost = 12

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

type Service struct {
	users    UserRepository
	sessions SessionRepository
	tokens   *platformauth.Tokens
	now      func() time.Time
}

type Tokens struct {
	AccessToken      string
	RefreshToken     string
	AccessExpiresIn  int64
	RefreshExpiresIn int64
}

func New(users UserRepository, sessions SessionRepository, tokens *platformauth.Tokens) *Service {
	return &Service{users: users, sessions: sessions, tokens: tokens, now: time.Now}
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

	tokenSet, err := service.createSession(ctx, user)
	if err != nil {
		return nil, Tokens{}, err
	}
	return user, tokenSet, nil
}

func (service *Service) Login(
	ctx context.Context,
	email, password string,
) (*models.User, Tokens, error) {
	email, err := validator.NormalizeEmail(email)
	if err != nil || len(password) == 0 || len(password) > 72 {
		return nil, Tokens{}, invalidCredentials()
	}
	user, err := service.users.ByEmail(ctx, email)
	if err != nil {
		var appErr *apperrors.Error
		if stderrors.As(err, &appErr) && appErr.Kind == apperrors.KindNotFound {
			return nil, Tokens{}, invalidCredentials()
		}
		return nil, Tokens{}, fmt.Errorf("find login account: %w", err)
	}
	if user.PasswordHash == nil ||
		bcrypt.CompareHashAndPassword([]byte(*user.PasswordHash), []byte(password)) != nil {
		return nil, Tokens{}, invalidCredentials()
	}

	tokenSet, err := service.createSession(ctx, user)
	if err != nil {
		return nil, Tokens{}, err
	}
	return user, tokenSet, nil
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
	return apperrors.Unauthenticated(fmt.Errorf("email or password is incorrect"))
}

func stringPointer(value string) *string {
	return &value
}
