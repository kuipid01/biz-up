package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/platform/access"
	"github.com/kuipid01/bizup/internal/platform/cache"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Repository interface {
	ActiveMembership(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	WorkspaceMembership(context.Context, uuid.UUID, uuid.UUID) (*models.Business, *models.BusinessMember, error)
	CanManage(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	ByIDForUser(context.Context, uuid.UUID, uuid.UUID) (*models.Business, error)
	ListForUser(context.Context, uuid.UUID) ([]models.Business, error)
	CreateOwned(context.Context, uuid.UUID, *models.Business) error
	CountOwned(context.Context, uuid.UUID) (int64, error)
	UpdateBusiness(context.Context, uuid.UUID, map[string]any) (*models.Business, error)
	DeleteBusiness(context.Context, uuid.UUID) error
	ListPendingDeletionsForOwner(context.Context, uuid.UUID, int) ([]models.Business, error)
	DueForDeletion(context.Context, time.Time, int) ([]models.Business, error)
	FinalizeBusinessDeletion(context.Context, uuid.UUID, time.Time) error
	ExportBusinessData(context.Context, uuid.UUID) (map[string]any, error)
	AddMember(context.Context, *models.BusinessMember) error
	MemberUserIDs(context.Context, uuid.UUID) ([]uuid.UUID, error)
}

type WorkspacePolicy interface {
	WorkspaceAllowance(context.Context, uuid.UUID) (limit int, planName string, subscribed bool, err error)
}

type Service struct {
	repository      Repository
	workspacePolicy WorkspacePolicy
	cache           *cache.Client
}

func New(repository Repository) *Service {
	return &Service{repository: repository}
}

// SetCache wires the shared cache for resolved memberships. A nil client keeps
// the direct database path used by unit tests.
func (service *Service) SetCache(client *cache.Client) {
	service.cache = client
}

// SetWorkspacePolicy wires the billing service after startup. It is kept as an
// interface so workspace creation does not depend on the billing module.
func (service *Service) SetWorkspacePolicy(policy WorkspacePolicy) {
	service.workspacePolicy = policy
}

type WorkspaceAllowance struct {
	Owned      int64  `json:"owned"`
	Limit      int    `json:"limit"`
	PlanName   string `json:"plan_name"`
	Subscribed bool   `json:"subscribed"`
}

func (service *Service) WorkspaceAllowance(ctx context.Context, userID uuid.UUID) (WorkspaceAllowance, error) {
	owned, err := service.repository.CountOwned(ctx, userID)
	if err != nil {
		return WorkspaceAllowance{}, err
	}
	result := WorkspaceAllowance{Owned: owned}
	if service.workspacePolicy == nil {
		return result, nil
	}
	limit, planName, subscribed, err := service.workspacePolicy.WorkspaceAllowance(ctx, userID)
	if err != nil {
		return WorkspaceAllowance{}, err
	}
	result.Limit = limit
	result.PlanName = planName
	result.Subscribed = subscribed
	return result, nil
}

func (service *Service) CanAccess(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	workspace, err := service.ResolveWorkspace(ctx, userID, businessID)
	if err != nil {
		return false, fmt.Errorf("authorize business access: %w", err)
	}
	return activeWorkspace(workspace), nil
}

// ResolveWorkspace is the source of truth for business access. It deliberately
// returns inactive memberships so middleware can tell "not a member" from
// "membership is suspended or not activated yet". The result is cached per
// business and user; staff and role changes delete the key.
func (service *Service) ResolveWorkspace(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*access.WorkspaceAccess, error) {
	load := func(ctx context.Context) (*access.WorkspaceAccess, bool, error) {
		workspace, err := service.resolveWorkspaceFromDatabase(ctx, userID, businessID)
		if err != nil {
			return nil, false, err
		}
		if workspace == nil {
			return nil, false, nil
		}
		return workspace, true, nil
	}
	if service.cache == nil {
		workspace, _, err := load(ctx)
		return workspace, err
	}
	return cache.Load(ctx, service.cache, cache.MembershipKey(businessID, userID),
		func(*access.WorkspaceAccess) time.Duration { return cache.MembershipTTL }, load)
}

func (service *Service) resolveWorkspaceFromDatabase(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*access.WorkspaceAccess, error) {
	business, member, err := service.repository.WorkspaceMembership(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace access: %w", err)
	}
	if business == nil || member == nil {
		return nil, nil
	}
	var extras []string
	if len(member.Permissions) > 0 {
		_ = json.Unmarshal(member.Permissions, &extras)
	}
	effective := access.Effective(member.Role, extras)
	permissions := make([]string, len(effective))
	for index, permission := range effective {
		permissions[index] = string(permission)
	}
	return &access.WorkspaceAccess{
		MembershipID: member.ID, UserID: member.UserID, BusinessID: member.BusinessID,
		Role: member.Role, Status: member.Status, BusinessStatus: business.Status,
		Permissions: permissions, JoinedAt: member.JoinedAt,
	}, nil
}

// InvalidateMembership drops the cached membership and permissions for one
// business user pair. Staff service calls it after every membership change.
func (service *Service) InvalidateMembership(ctx context.Context, businessID, userID uuid.UUID) {
	if service.cache == nil {
		return
	}
	service.cache.Delete(ctx, cache.MembershipKey(businessID, userID))
}

func activeWorkspace(workspace *access.WorkspaceAccess) bool {
	return workspace != nil &&
		workspace.BusinessStatus == models.BusinessStatusActive &&
		workspace.Status == models.MembershipStatusActive &&
		workspace.JoinedAt != nil
}

func (service *Service) CanUse(
	ctx context.Context,
	userID, businessID uuid.UUID,
	permission string,
) (bool, error) {
	workspace, err := service.ResolveWorkspace(ctx, userID, businessID)
	if err != nil {
		return false, err
	}
	if workspace == nil || permission == "" {
		return workspace != nil, nil
	}
	return workspace.Has(access.Permission(permission)), nil
}

func (service *Service) CanManage(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	workspace, err := service.ResolveWorkspace(ctx, userID, businessID)
	if err != nil {
		return false, fmt.Errorf("authorize business admin access: %w", err)
	}
	if !activeWorkspace(workspace) {
		return false, nil
	}
	return workspace.Role == models.BusinessRoleOwner || workspace.Role == models.BusinessRoleAdmin, nil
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

func (service *Service) ListForUser(ctx context.Context, userID uuid.UUID) ([]models.Business, error) {
	businesses, err := service.repository.ListForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list businesses for user: %w", err)
	}
	return businesses, nil
}

func (service *Service) UpdateForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
	input UpdateInput,
) (*models.Business, error) {
	allowed, err := service.CanUse(ctx, userID, businessID, string(access.BusinessSettings))
	if err != nil {
		return nil, fmt.Errorf("authorize business update: %w", err)
	}
	if !allowed {
		return nil, apperrors.Forbidden(fmt.Errorf("business settings permission required"))
	}
	updates := make(map[string]any)
	if input.Name != nil {
		updates["name"] = strings.TrimSpace(*input.Name)
	}
	if input.Description != nil {
		updates["description"] = strings.TrimSpace(*input.Description)
	}
	if input.BusinessType != nil {
		updates["business_type"] = strings.TrimSpace(*input.BusinessType)
	}
	if input.Country != nil {
		updates["country"] = strings.ToUpper(strings.TrimSpace(*input.Country))
	}
	if input.Currency != nil {
		updates["currency"] = strings.ToUpper(strings.TrimSpace(*input.Currency))
	}
	if input.Metadata != nil {
		updates["metadata"] = models.JSONB(*input.Metadata)
	}
	if len(updates) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("at least one business field must be provided"))
	}
	business, err := service.repository.UpdateBusiness(ctx, businessID, updates)
	if err != nil {
		return nil, fmt.Errorf("update business: %w", err)
	}
	return business, nil
}

// DeletionRecoveryPeriod is the time a workspace owner has to cancel a
// voluntary workspace deletion before the final deletion runs.
const DeletionRecoveryPeriod = 7 * 24 * time.Hour

// RequestDeletionForUser starts the seven-day recovery window. Only the
// workspace owner can request it. Normal access stops immediately because
// membership and workspace queries require an active business.
func (service *Service) RequestDeletionForUser(ctx context.Context, userID, businessID uuid.UUID) (*models.Business, error) {
	business, member, err := service.repository.WorkspaceMembership(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("load workspace for deletion: %w", err)
	}
	if business == nil || member == nil {
		return nil, apperrors.NotFound(fmt.Errorf("workspace not found"))
	}
	if member.Role != models.BusinessRoleOwner || member.Status != models.MembershipStatusActive || member.JoinedAt == nil {
		return nil, apperrors.Forbidden(fmt.Errorf("only the workspace owner can delete the workspace"))
	}
	if business.Status == models.BusinessStatusPendingDeletion {
		return business, nil
	}
	if business.Status != models.BusinessStatusActive {
		return nil, apperrors.Invalid(fmt.Errorf("workspace is not active"))
	}
	now := time.Now().UTC()
	scheduledFor := now.Add(DeletionRecoveryPeriod)
	updated, err := service.repository.UpdateBusiness(ctx, businessID, map[string]any{
		"status":                 models.BusinessStatusPendingDeletion,
		"deletion_requested_at":  now,
		"deletion_scheduled_for": scheduledFor,
		"deletion_requested_by":  userID,
	})
	if err != nil {
		return nil, err
	}
	service.invalidateMemberships(ctx, businessID)
	return updated, nil
}

// PendingDeletionsForOwner lists workspaces in the recovery window that this
// owner can still restore.
func (service *Service) PendingDeletionsForOwner(ctx context.Context, userID uuid.UUID) ([]models.Business, error) {
	return service.repository.ListPendingDeletionsForOwner(ctx, userID, 50)
}

// CancelDeletionForUser restores a workspace while the recovery window is open.
func (service *Service) CancelDeletionForUser(ctx context.Context, userID, businessID uuid.UUID) (*models.Business, error) {
	business, member, err := service.repository.WorkspaceMembership(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("load workspace for recovery: %w", err)
	}
	if business == nil || member == nil {
		return nil, apperrors.NotFound(fmt.Errorf("workspace not found"))
	}
	if member.Role != models.BusinessRoleOwner || member.Status != models.MembershipStatusActive || member.JoinedAt == nil {
		return nil, apperrors.Forbidden(fmt.Errorf("only the workspace owner can cancel deletion"))
	}
	if business.Status != models.BusinessStatusPendingDeletion {
		return nil, apperrors.Invalid(fmt.Errorf("workspace is not pending deletion"))
	}
	if business.DeletionScheduledFor != nil && !time.Now().UTC().Before(*business.DeletionScheduledFor) {
		return nil, apperrors.Conflict(fmt.Errorf("the recovery period has ended"))
	}
	updated, err := service.repository.UpdateBusiness(ctx, businessID, map[string]any{
		"status":                 models.BusinessStatusActive,
		"deletion_requested_at":  nil,
		"deletion_scheduled_for": nil,
		"deletion_requested_by":  nil,
	})
	if err != nil {
		return nil, err
	}
	service.invalidateMemberships(ctx, businessID)
	return updated, nil
}

// ExportForUser returns the workspace export for an owner or admin.
func (service *Service) ExportForUser(ctx context.Context, userID, businessID uuid.UUID) (map[string]any, error) {
	allowed, err := service.repository.CanManage(ctx, userID, businessID)
	if err != nil {
		return nil, fmt.Errorf("authorize workspace export: %w", err)
	}
	if !allowed {
		return nil, apperrors.Forbidden(fmt.Errorf("workspace owner or admin role required"))
	}
	return service.repository.ExportBusinessData(ctx, businessID)
}

// FinalizeDueDeletions runs the final deletion for workspaces whose recovery
// window ended. It is idempotent: once a workspace is closed it is no longer
// returned by DueForDeletion.
func (service *Service) FinalizeDueDeletions(ctx context.Context, now time.Time, limit int) (int, error) {
	due, err := service.repository.DueForDeletion(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	finalized := 0
	var firstErr error
	for i := range due {
		business := due[i]
		if err := service.repository.FinalizeBusinessDeletion(ctx, business.ID, now); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("finalize workspace %s: %w", business.ID, err)
			}
			continue
		}
		service.invalidateMemberships(ctx, business.ID)
		finalized++
	}
	return finalized, firstErr
}

// StartDeletionFinalizer runs the due-deletion pass in the background.
func (service *Service) StartDeletionFinalizer(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = service.FinalizeDueDeletions(ctx, time.Now().UTC(), 50)
			}
		}
	}()
}

// invalidateMemberships drops cached membership lookups so access changes take
// effect immediately.
func (service *Service) invalidateMemberships(ctx context.Context, businessID uuid.UUID) {
	if service.cache == nil {
		return
	}
	if members, err := service.repository.MemberUserIDs(ctx, businessID); err == nil {
		for _, memberID := range members {
			service.cache.Delete(ctx, cache.MembershipKey(businessID, memberID))
		}
	}
}

func (service *Service) DeleteForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
) error {
	allowed, err := service.repository.CanManage(ctx, userID, businessID)
	if err != nil {
		return fmt.Errorf("authorize business deletion: %w", err)
	}
	if !allowed {
		return apperrors.Forbidden(fmt.Errorf("business owner or admin role required"))
	}
	if err := service.repository.DeleteBusiness(ctx, businessID); err != nil {
		return fmt.Errorf("delete business: %w", err)
	}
	if service.cache != nil {
		if members, err := service.repository.MemberUserIDs(ctx, businessID); err == nil {
			for _, memberID := range members {
				service.cache.Delete(ctx, cache.MembershipKey(businessID, memberID))
			}
		}
	}
	return nil
}

type UpdateInput struct {
	Name         *string
	Description  *string
	BusinessType *string
	Country      *string
	Currency     *string
	Metadata     *[]byte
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
	allowance, err := service.WorkspaceAllowance(ctx, userID)
	if err != nil {
		return nil, err
	}
	// The first workspace is created during onboarding, before a plan is
	// selected. Every additional workspace requires a live account plan with
	// spare capacity.
	if allowance.Owned > 0 {
		if !allowance.Subscribed {
			return nil, apperrors.Conflict(fmt.Errorf("choose a subscription plan before creating another workspace"))
		}
		if allowance.Limit > 0 && allowance.Owned >= int64(allowance.Limit) {
			return nil, apperrors.Conflict(fmt.Errorf("your %s plan includes %d workspace%s; upgrade your plan to add another", allowance.PlanName, allowance.Limit, map[bool]string{true: "", false: "s"}[allowance.Limit == 1]))
		}
	}
	if err := service.repository.CreateOwned(ctx, userID, business); err != nil {
		return nil, fmt.Errorf("create business: %w", err)
	}
	return business, nil
}
