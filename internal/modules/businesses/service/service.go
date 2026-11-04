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
	ActiveMembership(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	ByIDForUser(context.Context, uuid.UUID, uuid.UUID) (*models.Business, error)
	CreateOwned(context.Context, uuid.UUID, *models.Business) error
	AddMember(context.Context, *models.BusinessMember) error
}

type Service struct {
	repository Repository
}

func New(repository Repository) *Service {
	return &Service{repository: repository}
}

func (service *Service) CanAccess(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	allowed, err := service.repository.ActiveMembership(ctx, userID, businessID)
	if err != nil {
		return false, fmt.Errorf("authorize business access: %w", err)
	}
	return allowed, nil
}

func (service *Service) GetForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*models.Business, error) {
	allowed, err := service.CanAccess(ctx, userID, businessID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apperrors.NotFound(fmt.Errorf("business not found"))
	}
	business, err := service.repository.ByIDForUser(ctx, userID, businessID)
	if err != nil {
		return nil, err
	}
	return business, nil
}

type CreateInput struct {
	Name         string
	Description  string
	BusinessType string
	Country      string
	Currency     string
	Metadata     models.JSONB
}

func (service *Service) CreateForUser(
	ctx context.Context,
	userID uuid.UUID,
	input CreateInput,
) (*models.Business, error) {
	business := &models.Business{
		Name:         strings.TrimSpace(input.Name),
		Description:  strings.TrimSpace(input.Description),
		BusinessType: strings.TrimSpace(input.BusinessType),
		Country:      strings.ToUpper(strings.TrimSpace(input.Country)),
		Currency:     strings.ToUpper(strings.TrimSpace(input.Currency)),
		Metadata:     input.Metadata,
		Status:       models.BusinessStatusActive,
	}
	if len(business.Metadata) == 0 {
		business.Metadata = models.JSONB(`{}`)
	}
	if business.Name == "" || len(business.Name) > 200 ||
		len(business.Description) > 2000 ||
		business.BusinessType == "" || len(business.BusinessType) > 100 {
		return nil, apperrors.Invalid(fmt.Errorf("business name and type are required"))
	}
	if len(business.Country) != 2 || len(business.Currency) != 3 {
		return nil, apperrors.Invalid(fmt.Errorf("country must be an ISO 3166-1 alpha-2 code and currency an ISO 4217 code"))
	}
	for _, character := range business.Country + business.Currency {
		if character < 'A' || character > 'Z' {
			return nil, apperrors.Invalid(fmt.Errorf("country and currency codes must contain uppercase ASCII letters"))
		}
	}
	if err := service.repository.CreateOwned(ctx, userID, business); err != nil {
		return nil, fmt.Errorf("create business: %w", err)
	}
	return business, nil
}
