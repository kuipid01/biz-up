package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

type Repository struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (repository *Repository) ActiveMembership(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	var count int64
	err := repository.db.WithContext(ctx).
		Model(&models.BusinessMember{}).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where(
			"business_members.user_id = ? AND business_members.business_id = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL "+
				"AND businesses.status = ?",
			userID,
			businessID,
			models.MembershipStatusActive,
			models.BusinessStatusActive,
		).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check business membership: %w", err)
	}
	return count != 0, nil
}

// WorkspaceMembership returns the business and this user's membership even when
// the membership is inactive. The service decides whether that is a 404 or a
// 403 so an invited/removed member gets a useful state.
func (repository *Repository) WorkspaceMembership(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*models.Business, *models.BusinessMember, error) {
	var business models.Business
	err := repository.db.WithContext(ctx).Where("id = ?", businessID).First(&business).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("load workspace: %w", err)
	}
	var member models.BusinessMember
	err = repository.db.WithContext(ctx).
		Where("business_id = ? AND user_id = ?", businessID, userID).
		First(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &business, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("load membership: %w", err)
	}
	return &business, &member, nil
}

func (repository *Repository) CanManage(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (bool, error) {
	var count int64
	err := repository.db.WithContext(ctx).
		Model(&models.BusinessMember{}).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where(
			"business_members.user_id = ? AND business_members.business_id = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL "+
				"AND business_members.role IN ? AND businesses.status = ?",
			userID,
			businessID,
			models.MembershipStatusActive,
			[]models.BusinessRole{models.BusinessRoleOwner, models.BusinessRoleAdmin},
			models.BusinessStatusActive,
		).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check business admin membership: %w", err)
	}
	return count != 0, nil
}

func (repository *Repository) ByIDForUser(
	ctx context.Context,
	userID, businessID uuid.UUID,
) (*models.Business, error) {
	var business models.Business
	err := repository.db.WithContext(ctx).
		Joins("JOIN business_members ON business_members.business_id = businesses.id").
		Where(
			"businesses.id = ? AND businesses.status = ? "+
				"AND business_members.user_id = ? AND business_members.status = ? "+
				"AND business_members.joined_at IS NOT NULL",
			businessID,
			models.BusinessStatusActive,
			userID,
			models.MembershipStatusActive,
		).
		First(&business).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("business not found"))
		}
		return nil, fmt.Errorf("find business for member: %w", err)
	}
	return &business, nil
}

func (repository *Repository) ListForUser(
	ctx context.Context,
	userID uuid.UUID,
) ([]models.Business, error) {
	var businesses []models.Business
	err := repository.db.WithContext(ctx).
		Model(&models.Business{}).
		Joins("JOIN business_members ON business_members.business_id = businesses.id").
		Where(
			"businesses.status = ? AND business_members.user_id = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL",
			models.BusinessStatusActive,
			userID,
			models.MembershipStatusActive,
		).
		Order("businesses.created_at ASC, businesses.id ASC").
		Find(&businesses).Error
	if err != nil {
		return nil, fmt.Errorf("find businesses for member: %w", err)
	}
	return businesses, nil
}

func (repository *Repository) UpdateBusiness(
	ctx context.Context,
	businessID uuid.UUID,
	updates map[string]any,
) (*models.Business, error) {
	result := repository.db.WithContext(ctx).
		Model(&models.Business{}).
		Where("id = ?", businessID).
		Updates(updates)
	if result.Error != nil {
		return nil, fmt.Errorf("update business fields: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return nil, apperrors.NotFound(fmt.Errorf("business not found"))
	}
	var business models.Business
	if err := repository.db.WithContext(ctx).First(&business, "id = ?", businessID).Error; err != nil {
		return nil, fmt.Errorf("reload updated business: %w", err)
	}
	return &business, nil
}

func (repository *Repository) DeleteBusiness(ctx context.Context, businessID uuid.UUID) error {
	result := repository.db.WithContext(ctx).Delete(&models.Business{}, "id = ?", businessID)
	if result.Error != nil {
		return fmt.Errorf("soft-delete business: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("business not found"))
	}
	return nil
}

func (repository *Repository) CountOwned(ctx context.Context, userID uuid.UUID) (int64, error) {
	var count int64
	err := repository.db.WithContext(ctx).
		Model(&models.BusinessMember{}).
		Joins("JOIN businesses ON businesses.id = business_members.business_id AND businesses.deleted_at IS NULL").
		Where(
			"business_members.user_id = ? AND business_members.role = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL "+
				"AND businesses.status = ?",
			userID,
			models.BusinessRoleOwner,
			models.MembershipStatusActive,
			models.BusinessStatusActive,
		).
		Count(&count).Error
	if err != nil {
		return 0, fmt.Errorf("count owned workspaces: %w", err)
	}
	return count, nil
}

// CreateOwned persists a business, its default hard pricing limits, and the
// creator's active owner membership as one unit.
func (repository *Repository) CreateOwned(
	ctx context.Context,
	ownerID uuid.UUID,
	business *models.Business,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(business).Error; err != nil {
			return fmt.Errorf("create business: %w", err)
		}
		basePricingPolicy := models.BusinessPricingPolicy{
			BusinessID:         business.ID,
			Version:            1,
			Currency:           business.Currency,
			MinAmountMinor:     0,
			MaxAmountMinor:     int64(^uint64(0) >> 1),
			MaxDiscountBPS:     0,
			NegotiationEnabled: false,
			EffectiveFrom:      time.Now().UTC(),
		}
		if err := tx.Create(&basePricingPolicy).Error; err != nil {
			return fmt.Errorf("create default business pricing guardrails: %w", err)
		}
		now := time.Now()
		member := models.BusinessMember{
			UserID:     ownerID,
			BusinessID: business.ID,
			Role:       models.BusinessRoleOwner,
			Status:     models.MembershipStatusActive,
			JoinedAt:   &now,
		}
		if err := tx.Create(&member).Error; err != nil {
			return fmt.Errorf("create business owner membership: %w", err)
		}
		return nil
	})
}

// MemberUserIDs lists every user with a membership row in the business so the
// service can clear cached memberships when the business is deleted.
func (repository *Repository) MemberUserIDs(
	ctx context.Context,
	businessID uuid.UUID,
) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := repository.db.WithContext(ctx).
		Model(&models.BusinessMember{}).
		Where("business_id = ?", businessID).
		Pluck("user_id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list business member users: %w", err)
	}
	return ids, nil
}

func (repository *Repository) AddMember(
	ctx context.Context,
	member *models.BusinessMember,
) error {
	member.Role = models.BusinessRole(strings.ToLower(strings.TrimSpace(string(member.Role))))
	if err := repository.db.WithContext(ctx).Create(member).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return apperrors.Conflict(fmt.Errorf("user is already a business member"))
		}
		return fmt.Errorf("add business member: %w", err)
	}
	return nil
}

// ListPendingDeletionsForOwner returns workspaces in the seven-day recovery
// window where this user is an active owner.
func (repository *Repository) ListPendingDeletionsForOwner(
	ctx context.Context,
	userID uuid.UUID,
	limit int,
) ([]models.Business, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var businesses []models.Business
	err := repository.db.WithContext(ctx).
		Model(&models.Business{}).
		Joins("JOIN business_members ON business_members.business_id = businesses.id").
		Where(
			"businesses.status = ? AND business_members.user_id = ? AND business_members.role = ? "+
				"AND business_members.status = ? AND business_members.joined_at IS NOT NULL",
			models.BusinessStatusPendingDeletion,
			userID,
			models.BusinessRoleOwner,
			models.MembershipStatusActive,
		).
		Order("businesses.deletion_scheduled_for ASC").
		Limit(limit).
		Find(&businesses).Error
	if err != nil {
		return nil, fmt.Errorf("list pending workspace deletions: %w", err)
	}
	return businesses, nil
}

// DueForDeletion returns workspaces whose recovery window has ended.
func (repository *Repository) DueForDeletion(
	ctx context.Context,
	now time.Time,
	limit int,
) ([]models.Business, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var businesses []models.Business
	err := repository.db.WithContext(ctx).
		Where("status = ? AND deletion_scheduled_for IS NOT NULL AND deletion_scheduled_for <= ?", models.BusinessStatusPendingDeletion, now).
		Order("deletion_scheduled_for ASC").
		Limit(limit).
		Find(&businesses).Error
	if err != nil {
		return nil, fmt.Errorf("list due workspace deletions: %w", err)
	}
	return businesses, nil
}

// deletionTables lists every business-scoped table that is removed at the end
// of the recovery window, children first. Tables that hold financial records
// (orders, wallets, billing) are intentionally not in this list; they are
// kept with personal links removed.
var deletionTables = []string{
	"analytics_ai_queries",
	"analytics_recaps",
	"analytics_daily_snapshots",
	"order_progress_media",
	"automation_notification_deliveries",
	"automation_node_executions",
	"automation_events",
	"automation_executions",
	"automation_workflow_versions",
	"automation_logs",
	"automation_rules",
	"automation_workflows",
	"automation_providers",
	"automation_riders",
	"email_provider_events",
	"email_template_purchases",
	"email_template_versions",
	"email_sends",
	"email_automations",
	"email_templates",
	"email_sender_addresses",
	"email_sender_domains",
	"business_email_settings",
	"delivery_ping",
	"delivery_provider_event",
	"delivery_provider_link",
	"delivery_events",
	"order_deliveries",
	"delivery_quote",
	"delivery_zone",
	"delivery_method_config",
	"delivery_settings",
	"rider_access_grants",
	"rider_sessions",
	"shipments",
	"customer_segment_memberships",
	"customer_segment_pricing_policies",
	"customer_pricing_policies",
	"customer_segments",
	"customer_imports",
	"customer_addresses",
	"customer_identities",
	"customer_sources",
	"customers",
	"conversation_attachments",
	"conversation_audit_events",
	"conversation_access_grants",
	"conversation_sessions",
	"conversation_messages",
	"conversations",
	"product_import_rows",
	"product_import_mappings",
	"product_imports",
	"pricing_audit_logs",
	"product_pricing_policies",
	"category_pricing_policies",
	"product_interactions",
	"recommendation_histories",
	"product_variants",
	"products",
	"business_schema_attributes",
	"business_schema_versions",
	"business_attribute_definitions",
	"business_pricing_policies",
	"negotiation_sessions",
	"channel_message_deliveries",
	"channel_connections",
	"payment_configs",
	"payment_settings",
	"bank_accounts",
	"payconnect_connections",
	"paystack_connections",
	"shipping_rates",
	"shipping_zones",
	"whatsapp_billing_settings",
	"audit_events",
	"jobs",
	"staff_invitations",
	"business_invitations",
	"business_members",
}

// ─── Deletion lifecycle ─────────────────────────────────────────────────────

// BeginDeletion moves an active business into pending_deletion atomically. It
// disables connected channels, remembers which ones it disabled, revokes the
// sessions of every member except the owner who requested deletion, and writes
// the audit event in the same transaction.
func (repository *Repository) BeginDeletion(
	ctx context.Context,
	businessID, requestedBy uuid.UUID,
	now, scheduledFor time.Time,
) (*models.Business, error) {
	var updated models.Business
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(
			"UPDATE businesses SET status = ?, deletion_requested_at = ?, deletion_scheduled_for = ?, "+
				"deletion_requested_by = ?, updated_at = ? WHERE id = ? AND status = ? AND deleted_at IS NULL",
			models.BusinessStatusPendingDeletion, now, scheduledFor, requestedBy, now, businessID, models.BusinessStatusActive,
		)
		if result.Error != nil {
			return fmt.Errorf("start workspace deletion: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return apperrors.Conflict(fmt.Errorf("workspace is not active"))
		}

		disabledIDs := make([]uuid.UUID, 0)
		if err := tx.Table("channel_connections").
			Where("business_id = ? AND status = ? AND deleted_at IS NULL", businessID, "connected").
			Pluck("id", &disabledIDs).Error; err != nil {
			return fmt.Errorf("load active channels: %w", err)
		}
		if len(disabledIDs) > 0 {
			if err := tx.Table("channel_connections").
				Where("id IN ? AND business_id = ?", disabledIDs, businessID).
				Update("status", "disabled").Error; err != nil {
				return fmt.Errorf("disable channels: %w", err)
			}
		}
		encoded, err := json.Marshal(disabledIDs)
		if err != nil {
			return fmt.Errorf("encode disabled channels: %w", err)
		}
		if err := tx.Exec(
			"UPDATE businesses SET deletion_disabled_channels = ?::jsonb WHERE id = ?",
			string(encoded), businessID,
		).Error; err != nil {
			return fmt.Errorf("store disabled channels: %w", err)
		}

		if err := tx.Exec(
			"DELETE FROM auth_sessions WHERE user_id IN "+
				"(SELECT user_id FROM business_members WHERE business_id = ? AND user_id <> ?)",
			businessID, requestedBy,
		).Error; err != nil {
			return fmt.Errorf("revoke member sessions: %w", err)
		}

		eventMetadata, _ := json.Marshal(map[string]any{
			"scheduled_for":     scheduledFor.UTC().Format(time.RFC3339),
			"disabled_channels": len(disabledIDs),
		})
		if err := tx.Create(&models.DataLifecycleEvent{
			BusinessID: &businessID, ActorUserID: &requestedBy, ActorType: "owner",
			EventType: "deletion_requested", TargetType: "business", TargetID: businessID.String(),
			Metadata: models.JSONB(eventMetadata), CreatedAt: now,
		}).Error; err != nil {
			return fmt.Errorf("record deletion request: %w", err)
		}

		if err := tx.First(&updated, "id = ?", businessID).Error; err != nil {
			return fmt.Errorf("reload deleted workspace: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// RestoreDeletion cancels a pending deletion while its recovery window is
// open. It restores only the channels this request disabled whose credentials
// are still valid. Expired or revoked credentials are left disabled.
func (repository *Repository) RestoreDeletion(
	ctx context.Context,
	businessID uuid.UUID,
	now time.Time,
) (*models.Business, error) {
	var updated models.Business
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var business models.Business
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&business, "id = ?", businessID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NotFound(fmt.Errorf("workspace not found"))
		}
		if err != nil {
			return fmt.Errorf("load workspace for recovery: %w", err)
		}
		if business.Status != models.BusinessStatusPendingDeletion {
			return apperrors.Invalid(fmt.Errorf("workspace is not pending deletion"))
		}
		if business.DeletionScheduledFor == nil || !now.Before(*business.DeletionScheduledFor) {
			return apperrors.Conflict(fmt.Errorf("the recovery period has ended"))
		}

		var disabledIDs []uuid.UUID
		if len(business.DeletionDisabledChannels) > 0 {
			_ = json.Unmarshal(business.DeletionDisabledChannels, &disabledIDs)
		}
		restored, skipped := 0, 0
		for _, connectionID := range disabledIDs {
			var connection models.ChannelConnection
			err := tx.Where("id = ? AND business_id = ? AND deleted_at IS NULL", connectionID, businessID).
				First(&connection).Error
			if err != nil {
				skipped++
				continue
			}
			if connection.Status != "disabled" {
				continue
			}
			var validCredentials int64
			if err := tx.Model(&models.ChannelCredential{}).
				Where("connection_id = ? AND credential_type IN ? AND (expires_at IS NULL OR expires_at > ?)",
					connectionID, []string{"access_token", "api_key"}, now).
				Count(&validCredentials).Error; err != nil {
				return fmt.Errorf("check channel credentials: %w", err)
			}
			if validCredentials == 0 {
				skipped++
				continue
			}
			if err := tx.Table("channel_connections").
				Where("id = ? AND business_id = ?", connectionID, businessID).
				Updates(map[string]any{"status": "connected", "updated_at": now}).Error; err != nil {
				return fmt.Errorf("restore channel: %w", err)
			}
			restored++
		}

		result := tx.Exec(
			"UPDATE businesses SET status = ?, deletion_requested_at = NULL, deletion_scheduled_for = NULL, "+
				"deletion_requested_by = NULL, deletion_disabled_channels = '[]'::jsonb, updated_at = ? "+
				"WHERE id = ? AND status = ?",
			models.BusinessStatusActive, now, businessID, models.BusinessStatusPendingDeletion,
		)
		if result.Error != nil {
			return fmt.Errorf("restore workspace: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return apperrors.Conflict(fmt.Errorf("workspace is no longer pending deletion"))
		}

		events := []struct {
			eventType string
			metadata  map[string]any
		}{
			{"recovery_requested", map[string]any{"disabled_channels": len(disabledIDs)}},
			{"deletion_cancelled", map[string]any{"channels_restored": restored, "channels_not_restored": skipped}},
		}
		for _, event := range events {
			encoded, _ := json.Marshal(event.metadata)
			if err := tx.Create(&models.DataLifecycleEvent{
				BusinessID: &businessID, ActorType: "owner",
				EventType: event.eventType, TargetType: "business", TargetID: businessID.String(),
				Metadata: models.JSONB(encoded), CreatedAt: now,
			}).Error; err != nil {
				return fmt.Errorf("record %s: %w", event.eventType, err)
			}
		}
		if err := tx.First(&updated, "id = ?", businessID).Error; err != nil {
			return fmt.Errorf("reload restored workspace: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// RecordLifecycleEvent appends one audit event. Metadata must not contain
// personal data or secrets.
func (repository *Repository) RecordLifecycleEvent(ctx context.Context, event *models.DataLifecycleEvent) error {
	if event.ID == uuid.Nil {
		event.ID = uuid.New()
	}
	if len(event.Metadata) == 0 {
		event.Metadata = models.JSONB(`{}`)
	}
	if event.ActorType == "" {
		event.ActorType = "system"
	}
	if err := repository.db.WithContext(ctx).Create(event).Error; err != nil {
		return fmt.Errorf("record lifecycle event: %w", err)
	}
	return nil
}

// ─── Workspace exports ──────────────────────────────────────────────────────

func (repository *Repository) CreateExport(ctx context.Context, export *models.WorkspaceExport) error {
	if export.ID == uuid.Nil {
		export.ID = uuid.New()
	}
	if export.Status == "" {
		export.Status = "pending"
	}
	if export.Format == "" {
		export.Format = "zip"
	}
	if err := repository.db.WithContext(ctx).Create(export).Error; err != nil {
		return fmt.Errorf("create workspace export: %w", err)
	}
	return nil
}

func (repository *Repository) ExportByID(ctx context.Context, businessID, exportID uuid.UUID) (*models.WorkspaceExport, error) {
	var export models.WorkspaceExport
	err := repository.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", exportID, businessID).
		First(&export).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load workspace export: %w", err)
	}
	return &export, nil
}

func (repository *Repository) PendingExports(ctx context.Context, now time.Time, limit int) ([]models.WorkspaceExport, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	var exports []models.WorkspaceExport
	staleBefore := now.Add(-15 * time.Minute)
	err := repository.db.WithContext(ctx).
		Where("status = 'pending' OR (status = 'processing' AND updated_at < ?)", staleBefore).
		Order("created_at ASC").Limit(limit).Find(&exports).Error
	if err != nil {
		return nil, fmt.Errorf("list pending exports: %w", err)
	}
	return exports, nil
}

func (repository *Repository) ClaimExport(ctx context.Context, exportID uuid.UUID, now time.Time) (bool, error) {
	staleBefore := now.Add(-15 * time.Minute)
	result := repository.db.WithContext(ctx).Model(&models.WorkspaceExport{}).
		Where("id = ? AND (status = 'pending' OR (status = 'processing' AND updated_at < ?))", exportID, staleBefore).
		Updates(map[string]any{"status": "processing", "updated_at": now})
	if result.Error != nil {
		return false, fmt.Errorf("claim workspace export: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

func (repository *Repository) CompleteExport(
	ctx context.Context,
	exportID uuid.UUID,
	filePath string,
	fileSize int64,
	now, expiresAt time.Time,
) error {
	err := repository.db.WithContext(ctx).Model(&models.WorkspaceExport{}).
		Where("id = ?", exportID).
		Updates(map[string]any{
			"status": "completed", "file_path": filePath, "file_size": fileSize,
			"error": "", "expires_at": expiresAt, "completed_at": now, "updated_at": now,
		}).Error
	if err != nil {
		return fmt.Errorf("complete workspace export: %w", err)
	}
	return nil
}

func (repository *Repository) FailExport(ctx context.Context, exportID uuid.UUID, message string, now time.Time) error {
	err := repository.db.WithContext(ctx).Model(&models.WorkspaceExport{}).
		Where("id = ?", exportID).
		Updates(map[string]any{"status": "failed", "error": message, "updated_at": now}).Error
	if err != nil {
		return fmt.Errorf("fail workspace export: %w", err)
	}
	return nil
}

func (repository *Repository) MarkExportExpired(ctx context.Context, exportID uuid.UUID, now time.Time) error {
	err := repository.db.WithContext(ctx).Model(&models.WorkspaceExport{}).
		Where("id = ? AND status = 'completed'", exportID).
		Updates(map[string]any{"status": "expired", "updated_at": now}).Error
	if err != nil {
		return fmt.Errorf("expire workspace export: %w", err)
	}
	return nil
}

func (repository *Repository) RecordExportDownload(ctx context.Context, exportID uuid.UUID, now time.Time) error {
	err := repository.db.WithContext(ctx).Model(&models.WorkspaceExport{}).
		Where("id = ?", exportID).
		Updates(map[string]any{"downloaded_at": now, "updated_at": now}).Error
	if err != nil {
		return fmt.Errorf("record export download: %w", err)
	}
	return nil
}

// ExpireExports marks completed exports past their link expiry and returns
// them so the worker can remove their files.
func (repository *Repository) ExpireExports(ctx context.Context, now time.Time) ([]models.WorkspaceExport, error) {
	var expired []models.WorkspaceExport
	err := repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("status = 'completed' AND expires_at IS NOT NULL AND expires_at <= ?", now).
			Limit(50).Find(&expired).Error; err != nil {
			return err
		}
		if len(expired) == 0 {
			return nil
		}
		ids := make([]uuid.UUID, 0, len(expired))
		for _, item := range expired {
			ids = append(ids, item.ID)
		}
		if err := tx.Model(&models.WorkspaceExport{}).Where("id IN ?", ids).
			Updates(map[string]any{"status": "expired", "updated_at": now}).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("expire workspace exports: %w", err)
	}
	return expired, nil
}

// ExportTables returns sanitised, business-scoped rows grouped by logical
// export file. It never returns encrypted channel credentials, password hashes
// or provider secrets.
func (repository *Repository) ExportTables(ctx context.Context, businessID uuid.UUID) (map[string][]map[string]any, error) {
	return exportTables(ctx, repository.db, businessID)
}

func exportTables(ctx context.Context, db *gorm.DB, businessID uuid.UUID) (map[string][]map[string]any, error) {
	db = db.WithContext(ctx)
	groups := map[string][]map[string]any{}

	var business map[string]any
	if err := db.Table("businesses").
		Select("id, name, description, business_type, country, currency, status, created_at, updated_at").
		Where("id = ?", businessID).Take(&business).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("export business: %w", err)
	}
	if business != nil {
		groups["business"] = []map[string]any{sanitizeExportRow(business)}
	}

	members := []map[string]any{}
	if err := db.Raw(
		"SELECT u.first_name, u.last_name, u.email, m.role, m.status, m.joined_at "+
			"FROM business_members m JOIN users u ON u.id = m.user_id WHERE m.business_id = ?",
		businessID,
	).Scan(&members).Error; err != nil {
		return nil, fmt.Errorf("export members: %w", err)
	}
	groups["members"] = sanitizeExportRows(members)

	scoped := []string{
		"categories", "products", "product_variants", "customers", "customer_identities",
		"customer_addresses", "customer_sources", "customer_pricing_policies",
		"customer_segment_memberships", "customer_imports", "product_imports",
		"orders", "conversations", "conversation_messages", "conversation_attachments",
		"channel_connections", "order_deliveries", "delivery_events", "order_progress_media",
		"delivery_settings", "delivery_zone", "delivery_method_config",
		"shipping_zones", "shipping_rates", "business_pricing_policies",
		"business_email_settings", "business_subscriptions", "billing_invoices",
		"bank_accounts",
	}
	for _, table := range scoped {
		rows := []map[string]any{}
		if err := db.Table(table).Where("business_id = ?", businessID).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("export %s: %w", table, err)
		}
		groups[table] = sanitizeExportRows(rows)
	}

	orderItems := []map[string]any{}
	if err := db.Raw(
		"SELECT oi.* FROM order_items oi JOIN orders o ON o.id = oi.order_id WHERE o.business_id = ?",
		businessID,
	).Scan(&orderItems).Error; err != nil {
		return nil, fmt.Errorf("export order items: %w", err)
	}
	groups["order_items"] = sanitizeExportRows(orderItems)

	invoiceItems := []map[string]any{}
	if err := db.Raw(
		"SELECT ii.* FROM invoice_items ii JOIN billing_invoices i ON i.id = ii.invoice_id WHERE i.business_id = ?",
		businessID,
	).Scan(&invoiceItems).Error; err != nil {
		return nil, fmt.Errorf("export invoice items: %w", err)
	}
	groups["invoice_items"] = sanitizeExportRows(invoiceItems)

	walletSummary := []map[string]any{}
	if err := db.Raw(
		"SELECT id, currency, balance_minor, low_balance_threshold_minor, created_at, updated_at "+
			"FROM business_wallets WHERE business_id = ?", businessID,
	).Scan(&walletSummary).Error; err != nil {
		return nil, fmt.Errorf("export wallet: %w", err)
	}
	groups["wallet"] = sanitizeExportRows(walletSummary)

	transactions := []map[string]any{}
	if err := db.Raw(
		"SELECT t.* FROM wallet_transactions t JOIN business_wallets w ON w.id = t.wallet_id "+
			"WHERE w.business_id = ? ORDER BY t.created_at ASC",
		businessID,
	).Scan(&transactions).Error; err != nil {
		return nil, fmt.Errorf("export wallet transactions: %w", err)
	}
	groups["wallet_transactions"] = sanitizeExportRows(transactions)

	events := []map[string]any{}
	if err := db.Table("data_lifecycle_events").Where("business_id = ?", businessID).
		Order("created_at ASC").Find(&events).Error; err == nil {
		groups["lifecycle_events"] = sanitizeExportRows(events)
	}
	return groups, nil
}

func sanitizeExportRows(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, sanitizeExportRow(row))
	}
	return out
}

var sensitiveExportKeys = []string{
	"password", "passwd", "secret", "token", "encrypted", "credential",
	"api_key", "apikey", "private_key", "passphrase", "authorization", "signature",
}

func isSensitiveExportKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, part := range sensitiveExportKeys {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return false
}

func sanitizeExportRow(row map[string]any) map[string]any {
	out := make(map[string]any, len(row))
	for key, value := range row {
		if isSensitiveExportKey(key) {
			continue
		}
		out[key] = sanitizeExportValue(value)
	}
	return out
}

func sanitizeExportValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return sanitizeExportRow(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, sanitizeExportValue(item))
		}
		return out
	case []byte:
		return sanitizeJSONText(string(typed), string(typed))
	case string:
		return sanitizeJSONText(typed, typed)
	default:
		return value
	}
}

func sanitizeJSONText(text string, fallback any) any {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var decoded any
		if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
			return sanitizeExportValue(decoded)
		}
	}
	return fallback
}

// ExportBusinessData keeps the original synchronous JSON endpoint working on
// top of the same sanitised, business-scoped export tables.
func (repository *Repository) ExportBusinessData(
	ctx context.Context,
	businessID uuid.UUID,
) (map[string]any, error) {
	tables, err := repository.ExportTables(ctx, businessID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"exported_at":    time.Now().UTC().Format(time.RFC3339),
		"format_version": 2,
	}
	for key, rows := range tables {
		out[key] = rows
	}
	return out, nil
}

func normalizeMediaURLs(urls []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

// collectBusinessMediaURLs reads stored media URLs owned by the workspace
// before its database rows are deleted.
func collectBusinessMediaURLs(tx *gorm.DB, businessID uuid.UUID) ([]string, error) {
	var urls []string
	queries := []string{
		"SELECT url FROM conversation_attachments WHERE business_id = ? AND url <> ''",
		"SELECT media_url FROM conversation_messages WHERE business_id = ? AND media_url <> ''",
		"SELECT url FROM order_progress_media WHERE business_id = ? AND url <> ''",
	}
	for _, query := range queries {
		var found []string
		if err := tx.Raw(query, businessID).Scan(&found).Error; err != nil {
			return nil, err
		}
		urls = append(urls, found...)
	}
	return normalizeMediaURLs(urls), nil
}

// ─── Media cleanup queue ────────────────────────────────────────────────────

func (repository *Repository) DueCleanupJobs(ctx context.Context, now time.Time, limit int) ([]models.MediaCleanupJob, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var jobs []models.MediaCleanupJob
	err := repository.db.WithContext(ctx).
		Where("status = 'pending' AND next_attempt_at <= ?", now).
		Order("next_attempt_at ASC, created_at ASC").Limit(limit).Find(&jobs).Error
	if err != nil {
		return nil, fmt.Errorf("list media cleanup jobs: %w", err)
	}
	return jobs, nil
}

func (repository *Repository) CompleteCleanupJob(ctx context.Context, jobID uuid.UUID, now time.Time) error {
	err := repository.db.WithContext(ctx).Model(&models.MediaCleanupJob{}).
		Where("id = ?", jobID).
		Updates(map[string]any{"status": "completed", "last_error": "", "updated_at": now}).Error
	if err != nil {
		return fmt.Errorf("complete media cleanup job: %w", err)
	}
	return nil
}

func (repository *Repository) RetryCleanupJob(
	ctx context.Context,
	jobID uuid.UUID,
	attempts int,
	message string,
	nextAttempt time.Time,
	now time.Time,
) error {
	err := repository.db.WithContext(ctx).Model(&models.MediaCleanupJob{}).
		Where("id = ?", jobID).
		Updates(map[string]any{
			"status": "pending", "attempts": attempts, "last_error": message,
			"next_attempt_at": nextAttempt, "updated_at": now,
		}).Error
	if err != nil {
		return fmt.Errorf("retry media cleanup job: %w", err)
	}
	return nil
}

func (repository *Repository) FailCleanupJob(
	ctx context.Context,
	jobID uuid.UUID,
	attempts int,
	message string,
	now time.Time,
) error {
	err := repository.db.WithContext(ctx).Model(&models.MediaCleanupJob{}).
		Where("id = ?", jobID).
		Updates(map[string]any{
			"status": "failed", "attempts": attempts, "last_error": message, "updated_at": now,
		}).Error
	if err != nil {
		return fmt.Errorf("fail media cleanup job: %w", err)
	}
	return nil
}

// FinalizeBusinessDeletion performs the final step after the seven-day
// recovery window:
//   - removes workspace operating data and all channel credentials;
//   - removes staff memberships and invitations;
//   - anonymises the business row (kept so retained financial records still
//     have a valid owner);
//   - keeps order, wallet and billing records for financial record keeping,
//     with the customer and conversation links removed from orders;
//   - queues external media objects for durable deletion;
//   - anonymises each former member's login when that user has no other
//     workspace membership, and revokes their sessions.
//
// It is idempotent: a workspace that is already closed is left untouched.
func (repository *Repository) FinalizeBusinessDeletion(
	ctx context.Context,
	businessID uuid.UUID,
	now time.Time,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var business models.Business
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&business, "id = ?", businessID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load workspace for purge: %w", err)
		}
		if business.Status != models.BusinessStatusPendingDeletion {
			return nil
		}
		if business.DeletionScheduledFor != nil && now.Before(*business.DeletionScheduledFor) {
			return fmt.Errorf("workspace recovery window has not ended")
		}

		var memberUserIDs []uuid.UUID
		if err := tx.Model(&models.BusinessMember{}).
			Where("business_id = ?", businessID).
			Pluck("user_id", &memberUserIDs).Error; err != nil {
			return fmt.Errorf("load workspace members: %w", err)
		}

		mediaURLs, err := collectBusinessMediaURLs(tx, businessID)
		if err != nil {
			return fmt.Errorf("collect workspace media: %w", err)
		}

		// Detach retained orders from removed customer and conversation rows.
		if err := tx.Exec("UPDATE orders SET customer_id = NULL, conversation_id = NULL WHERE business_id = ?", businessID).Error; err != nil {
			return fmt.Errorf("anonymize retained orders: %w", err)
		}

		// Product provenance references products and import rows with RESTRICT.
		if err := tx.Exec(
			"DELETE FROM product_data_provenance WHERE product_id IN (SELECT id FROM products WHERE business_id = ?) "+
				"OR product_variant_id IN (SELECT id FROM product_variants WHERE business_id = ?) "+
				"OR import_row_id IN (SELECT id FROM product_import_rows WHERE business_id = ?)",
			businessID, businessID, businessID,
		).Error; err != nil {
			return fmt.Errorf("delete product provenance: %w", err)
		}

		// Raw webhook payloads hang from channel connections; delete them
		// explicitly before the connections themselves.
		if err := tx.Exec(
			"DELETE FROM channel_webhook_events WHERE connection_id IN (SELECT id FROM channel_connections WHERE business_id = ?)",
			businessID,
		).Error; err != nil {
			return fmt.Errorf("delete webhook payloads: %w", err)
		}

		for _, table := range deletionTables {
			if err := tx.Exec("DELETE FROM "+table+" WHERE business_id = ?", businessID).Error; err != nil {
				return fmt.Errorf("delete %s: %w", table, err)
			}
		}

		if len(mediaURLs) > 0 {
			encoded, err := json.Marshal(mediaURLs)
			if err != nil {
				return fmt.Errorf("encode media cleanup urls: %w", err)
			}
			job := models.MediaCleanupJob{
				ID: uuid.New(), BusinessID: &businessID, URLs: models.JSONB(encoded),
				Status: "pending", NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.Create(&job).Error; err != nil {
				return fmt.Errorf("queue media cleanup: %w", err)
			}
		}

		// Anonymise the business row but keep it for financial records.
		if err := tx.Exec(
			"UPDATE businesses SET name = ?, description = '', business_type = ?, metadata = '{}'::jsonb, "+
				"status = ?, deletion_requested_at = NULL, deletion_scheduled_for = NULL, deletion_requested_by = NULL, "+
				"deletion_disabled_channels = '[]'::jsonb, deleted_at = ?, updated_at = ? WHERE id = ?",
			"Deleted workspace", "deleted", models.BusinessStatusClosed, now, now, businessID,
		).Error; err != nil {
			return fmt.Errorf("anonymize business: %w", err)
		}

		// Anonymise logins that no longer belong to any workspace.
		for _, userID := range memberUserIDs {
			var remaining int64
			if err := tx.Model(&models.BusinessMember{}).Where("user_id = ?", userID).Count(&remaining).Error; err != nil {
				return fmt.Errorf("count remaining memberships: %w", err)
			}
			if remaining > 0 {
				continue
			}
			email := fmt.Sprintf("deleted-%s@deleted.biztika.invalid", userID.String())
			if err := tx.Exec(
				"UPDATE users SET first_name = ?, last_name = ?, email = ?, password_hash = ?, google_subject = NULL, phone = '', deleted_at = ?, updated_at = ? WHERE id = ?",
				"Deleted", "User", email, "!deleted!", now, now, userID,
			).Error; err != nil {
				return fmt.Errorf("anonymize user: %w", err)
			}
			if err := tx.Exec("DELETE FROM auth_sessions WHERE user_id = ?", userID).Error; err != nil {
				return fmt.Errorf("remove user sessions: %w", err)
			}
		}
		return nil
	})
}
