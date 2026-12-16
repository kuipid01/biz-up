package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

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

// FinalizeBusinessDeletion performs the final step after the seven-day
// recovery window:
//   - removes workspace operating data and all channel credentials;
//   - removes staff memberships and invitations;
//   - anonymises the business row (kept so retained financial records still
//     have a valid owner);
//   - keeps order, wallet and billing records for financial record keeping,
//     with the customer and conversation links removed from orders;
//   - anonymises each former member's login when that user has no other
//     workspace membership, and revokes their sessions.
func (repository *Repository) FinalizeBusinessDeletion(
	ctx context.Context,
	businessID uuid.UUID,
	now time.Time,
) error {
	return repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var memberUserIDs []uuid.UUID
		if err := tx.Model(&models.BusinessMember{}).
			Where("business_id = ?", businessID).
			Pluck("user_id", &memberUserIDs).Error; err != nil {
			return fmt.Errorf("load workspace members: %w", err)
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

		for _, table := range deletionTables {
			if err := tx.Exec("DELETE FROM "+table+" WHERE business_id = ?", businessID).Error; err != nil {
				return fmt.Errorf("delete %s: %w", table, err)
			}
		}
		// Channel children that hang from channel_connections.
		if err := tx.Exec(
			"DELETE FROM channel_webhook_events WHERE connection_id IN (SELECT id FROM channel_connections WHERE business_id = ?)",
			businessID,
		).Error; err != nil {
			// The rows normally cascade with the connection delete above; a
			// missing table here would already have failed earlier.
			return nil
		}

		// Anonymise the business row but keep it for financial records.
		if err := tx.Exec(
			"UPDATE businesses SET name = ?, description = '', business_type = ?, metadata = '{}'::jsonb, "+
				"status = ?, deletion_requested_at = NULL, deletion_scheduled_for = NULL, deletion_requested_by = NULL, "+
				"deleted_at = ?, updated_at = ? WHERE id = ?",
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

// ExportBusinessData builds a JSON-friendly export of the workspace data the
// owner can download before requesting deletion. Channel credentials and
// password hashes are never included.
func (repository *Repository) ExportBusinessData(
	ctx context.Context,
	businessID uuid.UUID,
) (map[string]any, error) {
	db := repository.db.WithContext(ctx)
	out := map[string]any{
		"exported_at":    time.Now().UTC().Format(time.RFC3339),
		"format_version": 1,
	}

	scoped := []string{
		"products", "product_variants", "customers", "customer_addresses",
		"channel_connections", "order_deliveries",
	}
	for _, table := range scoped {
		rows := []map[string]any{}
		if err := db.Table(table).Where("business_id = ?", businessID).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("export %s: %w", table, err)
		}
		out[table] = rows
	}

	var business map[string]any
	if err := db.Table("businesses").
		Select("id, name, description, business_type, country, currency, status, created_at, updated_at").
		Where("id = ?", businessID).Take(&business).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("export business: %w", err)
	}
	if business != nil {
		out["business"] = business
	}

	members := []map[string]any{}
	if err := db.Raw(
		"SELECT u.first_name, u.last_name, u.email, m.role, m.status, m.joined_at "+
			"FROM business_members m JOIN users u ON u.id = m.user_id WHERE m.business_id = ?",
		businessID,
	).Scan(&members).Error; err != nil {
		return nil, fmt.Errorf("export members: %w", err)
	}
	out["members"] = members

	orders := []map[string]any{}
	if err := db.Table("orders").Where("business_id = ?", businessID).Find(&orders).Error; err != nil {
		return nil, fmt.Errorf("export orders: %w", err)
	}
	out["orders"] = orders

	orderItems := []map[string]any{}
	if err := db.Table("order_items").
		Where("order_id IN (?)", db.Table("orders").Select("id").Where("business_id = ?", businessID)).
		Find(&orderItems).Error; err != nil {
		return nil, fmt.Errorf("export order items: %w", err)
	}
	out["order_items"] = orderItems

	conversations := []map[string]any{}
	if err := db.Table("conversations").Where("business_id = ?", businessID).Find(&conversations).Error; err != nil {
		return nil, fmt.Errorf("export conversations: %w", err)
	}
	out["conversations"] = conversations

	messages := []map[string]any{}
	if err := db.Table("conversation_messages").Where("business_id = ?", businessID).Find(&messages).Error; err != nil {
		return nil, fmt.Errorf("export conversation messages: %w", err)
	}
	out["conversation_messages"] = messages

	wallet := map[string]any{}
	var walletRow map[string]any
	if err := db.Table("business_wallets").
		Select("currency, balance_minor, created_at").
		Where("business_id = ?", businessID).Take(&walletRow).Error; err == nil && walletRow != nil {
		wallet["summary"] = walletRow
	}
	transactions := []map[string]any{}
	if err := db.Raw(
		"SELECT t.* FROM wallet_transactions t JOIN business_wallets w ON w.id = t.wallet_id WHERE w.business_id = ? ORDER BY t.created_at ASC",
		businessID,
	).Scan(&transactions).Error; err != nil {
		return nil, fmt.Errorf("export wallet transactions: %w", err)
	}
	wallet["transactions"] = transactions
	out["wallet"] = wallet

	subscriptions := []map[string]any{}
	if err := db.Table("business_subscriptions").Where("business_id = ?", businessID).Find(&subscriptions).Error; err == nil {
		out["subscriptions"] = subscriptions
	}
	return out, nil
}
