package handler

import (
	"context"
	"fmt"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/auth/dto"
	authservice "github.com/kuipid01/bizup/internal/modules/auth/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type AuthService interface {
	Register(ctx context.Context, firstName, lastName, email, password string) (*models.User, authservice.Tokens, error)
	Login(ctx context.Context, email, password string) (*models.User, authservice.Tokens, error)
	Refresh(ctx context.Context, refreshToken string) (*models.User, authservice.Tokens, error)
	Logout(ctx context.Context, refreshToken string) error
	RequestEmailVerification(ctx context.Context, email string) error
	VerifyEmail(ctx context.Context, email, code string) (*models.User, error)
	RequestPasswordReset(ctx context.Context, email string) error
	ResetPassword(ctx context.Context, email, code, newPassword string) error
	ChangePassword(ctx context.Context, userID uuid.UUID, currentPassword, newPassword string) error
}

type Handler struct {
	service AuthService
}

func New(service AuthService) *Handler {
	return &Handler{service: service}
}

func (handler *Handler) Register(c fiber.Ctx) error {
	var request dto.RegisterRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {

		return apperrors.Invalid(err)
	}
	user, _, err := handler.service.Register(
		c.Context(),
		request.FirstName,
		request.LastName,
		request.Email,
		request.Password,
	)
	if err != nil {
		return err
	}
	return c.Status(fiber.StatusCreated).JSON(dto.RegistrationResponse{
		EmailVerificationRequired: true,
		User:                      userResponse(user),
	})
}

func (handler *Handler) Login(c fiber.Ctx) error {
	var request dto.LoginRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.UnauthenticatedWithPublicMessage(
			fmt.Errorf("email or password is incorrect"),
			"email or password is incorrect",
		)
	}
	user, tokens, err := handler.service.Login(c.Context(), request.Email, request.Password)
	if err != nil {
		return err
	}
	return c.JSON(tokenResponse(user, tokens))
}

func (handler *Handler) Refresh(c fiber.Ctx) error {
	var request dto.RefreshRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Unauthenticated(fmt.Errorf("invalid refresh token"))
	}
	user, tokens, err := handler.service.Refresh(c.Context(), request.RefreshToken)
	if err != nil {
		return err
	}
	return c.JSON(tokenResponse(user, tokens))
}

func (handler *Handler) Logout(c fiber.Ctx) error {
	var request dto.RefreshRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Unauthenticated(fmt.Errorf("invalid refresh token"))
	}
	if err := handler.service.Logout(c.Context(), request.RefreshToken); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (handler *Handler) RequestEmailVerification(c fiber.Ctx) error {
	var request dto.EmailRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	if err := handler.service.RequestEmailVerification(c.Context(), request.Email); err != nil {
		return err
	}
	return codeRequestAccepted(c)
}

func (handler *Handler) VerifyEmail(c fiber.Ctx) error {
	var request dto.VerifyEmailRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	user, err := handler.service.VerifyEmail(c.Context(), request.Email, request.Code)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{
		"email_verified": true,
		"user":           userResponse(user),
	})
}

func (handler *Handler) RequestPasswordReset(c fiber.Ctx) error {
	var request dto.EmailRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	if err := handler.service.RequestPasswordReset(c.Context(), request.Email); err != nil {
		return err
	}
	return codeRequestAccepted(c)
}

func (handler *Handler) ResetPassword(c fiber.Ctx) error {
	var request dto.ResetPasswordRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	if err := handler.service.ResetPassword(
		c.Context(), request.Email, request.Code, request.NewPassword,
	); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (handler *Handler) ChangePassword(c fiber.Ctx) error {
	var request dto.ChangePasswordRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	if err := handler.service.ChangePassword(
		c.Context(), userID, request.CurrentPassword, request.NewPassword,
	); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func codeRequestAccepted(c fiber.Ctx) error {
	return c.JSON(fiber.Map{
		"message": "If the account is eligible, a code has been sent.",
	})
}

func tokenResponse(user *models.User, tokens authservice.Tokens) dto.TokenResponse {
	return dto.TokenResponse{
		TokenType:        "Bearer",
		AccessToken:      tokens.AccessToken,
		RefreshToken:     tokens.RefreshToken,
		AccessExpiresIn:  tokens.AccessExpiresIn,
		RefreshExpiresIn: tokens.RefreshExpiresIn,
		User: dto.UserResponse{
			ID:              user.ID.String(),
			FirstName:       user.FirstName,
			LastName:        user.LastName,
			Email:           user.Email,
			EmailVerifiedAt: user.EmailVerifiedAt,
		},
	}
}

func userResponse(user *models.User) dto.UserResponse {
	return dto.UserResponse{
		ID:              user.ID.String(),
		FirstName:       user.FirstName,
		LastName:        user.LastName,
		Email:           user.Email,
		EmailVerifiedAt: user.EmailVerifiedAt,
	}
}
