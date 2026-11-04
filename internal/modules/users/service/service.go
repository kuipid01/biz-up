package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Repository interface {
	ByID(context.Context, uuid.UUID) (*models.User, error)
	UpdateProfile(context.Context, uuid.UUID, string, string, string) (*models.User, error)
}

type Service struct {
	repository Repository
}

func New(repository Repository) *Service {
	return &Service{repository: repository}
}

func (service *Service) Get(ctx context.Context, userID uuid.UUID) (*models.User, error) {
	return service.repository.ByID(ctx, userID)
}

func (service *Service) UpdateProfile(
	ctx context.Context,
	userID uuid.UUID,
	firstName, lastName, phone string,
) (*models.User, error) {
	firstName = strings.TrimSpace(firstName)
	lastName = strings.TrimSpace(lastName)
	phone = strings.TrimSpace(phone)
	if firstName == "" || len(firstName) > 100 || lastName == "" || len(lastName) > 100 {
		return nil, apperrors.Invalid(fmt.Errorf("first and last name are required"))
	}
	if len(phone) > 32 {
		return nil, apperrors.Invalid(fmt.Errorf("phone must be at most 32 characters"))
	}
	return service.repository.UpdateProfile(ctx, userID, firstName, lastName, phone)
}
