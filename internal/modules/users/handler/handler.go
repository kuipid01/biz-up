package handler

import (
	"fmt"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/users/dto"
	"github.com/kuipid01/bizup/internal/modules/users/service"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Handler struct {
	service *service.Service
}

func New(service *service.Service) *Handler {
	return &Handler{service: service}
}

func (handler *Handler) Get(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	user, err := handler.service.Get(c.Context(), userID)
	if err != nil {
		return err
	}
	return c.JSON(userResponse(user))
}

func (handler *Handler) UpdateProfile(c fiber.Ctx) error {
	userID, ok := c.Locals("user_id").(uuid.UUID)
	if !ok {
		return apperrors.Unauthenticated(nil)
	}
	var request dto.UpdateProfileRequest
	if err := c.Bind().JSON(&request); err != nil {
		return apperrors.Invalid(fmt.Errorf("invalid JSON request"))
	}
	if err := request.Validate(); err != nil {
		return apperrors.Invalid(err)
	}
	user, err := handler.service.UpdateProfile(
		c.Context(), userID, request.FirstName, request.LastName, request.Phone,
	)
	if err != nil {
		return err
	}
	return c.JSON(userResponse(user))
}

func userResponse(user *models.User) dto.UserResponse {
	return dto.UserResponse{
		ID:              user.ID.String(),
		FirstName:       user.FirstName,
		LastName:        user.LastName,
		Email:           user.Email,
		Phone:           user.Phone,
		EmailVerifiedAt: user.EmailVerifiedAt,
		CreatedAt:       user.CreatedAt,
	}
}
