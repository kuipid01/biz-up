package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func (s *Service) WhatsAppBillingSetting(ctx context.Context, businessID, connectionID uuid.UUID) (*WhatsAppBillingSetting, error) {
	var row WhatsAppBillingSetting
	err := s.repo.DB().WithContext(ctx).Where("business_id = ? AND connection_id = ?", businessID, connectionID).First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return &WhatsAppBillingSetting{BusinessID: businessID, ConnectionID: connectionID, BillingMode: "merchant_direct", ServiceAllowance: 1000, CountryCode: "NG"}, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Service) ListWhatsAppBillingSettings(ctx context.Context, businessID uuid.UUID) ([]WhatsAppBillingSetting, error) {
	var rows []WhatsAppBillingSetting
	if err := s.repo.DB().WithContext(ctx).Where("business_id = ?", businessID).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Service) UpdateWhatsAppBillingSetting(ctx context.Context, actorID, businessID, connectionID uuid.UUID, mode string, allowance int64, country string) (*WhatsAppBillingSetting, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "merchant_direct" && mode != "managed" {
		return nil, apperrors.Invalid(fmt.Errorf("billing_mode must be merchant_direct or managed"))
	}
	if allowance < 0 {
		return nil, apperrors.Invalid(fmt.Errorf("service_allowance cannot be negative"))
	}
	country = strings.ToUpper(strings.TrimSpace(country))
	if len(country) != 2 {
		country = "NG"
	}
	var connection struct {
		ID         uuid.UUID
		BusinessID uuid.UUID
		Provider   string
	}
	if err := s.repo.DB().WithContext(ctx).Table("channel_connections").Select("id, business_id, provider").
		Where("id = ? AND business_id = ?", connectionID, businessID).Scan(&connection).Error; err != nil {
		return nil, err
	}
	if connection.ID == uuid.Nil {
		return nil, apperrors.NotFound(fmt.Errorf("whatsapp connection not found"))
	}
	row := &WhatsAppBillingSetting{BusinessID: businessID, ConnectionID: connectionID, BillingMode: mode, ServiceAllowance: allowance, CountryCode: country}
	if err := s.repo.DB().WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "connection_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"billing_mode", "service_allowance", "country_code", "updated_at"}),
	}).Create(row).Error; err != nil {
		return nil, err
	}
	_ = s.repo.CreateAuditLog(ctx, &AuditLog{ActorUserID: &actorID, BusinessID: &businessID, Action: "whatsapp_billing.update",
		EntityType: "whatsapp_billing_setting", EntityID: connectionID.String(),
		After: jsonb(map[string]any{"billing_mode": mode, "service_allowance": allowance, "country_code": country})})
	return s.WhatsAppBillingSetting(ctx, businessID, connectionID)
}

// RecordWhatsAppDelivery bills only deliveries confirmed by the provider and
// only when the connection is in managed billing mode.
func (s *Service) RecordWhatsAppDelivery(ctx context.Context, delivery *models.ChannelMessageDelivery, occurredAt time.Time) error {
	if delivery == nil || delivery.ProviderMessageID == "" || delivery.BusinessID == uuid.Nil {
		return nil
	}
	setting, err := s.WhatsAppBillingSetting(ctx, delivery.BusinessID, delivery.ConnectionID)
	if err != nil {
		return err
	}
	if setting.BillingMode != "managed" {
		return nil
	}
	category := strings.ToLower(strings.TrimSpace(delivery.MessageCategory))
	switch category {
	case "marketing", "utility", "authentication", "service":
	default:
		category = "service"
	}
	serviceKey := "whatsapp_" + category
	periodStart := time.Date(occurredAt.Year(), occurredAt.Month(), 1, 0, 0, 0, 0, time.UTC)
	if category == "service" && setting.ServiceAllowance > 0 {
		var used int64
		_ = s.repo.DB().WithContext(ctx).Model(&UsageEvent{}).
			Select("COALESCE(SUM(quantity),0)").
			Where("business_id = ? AND service_key = ? AND related_entity_type = ? AND related_entity_id = ? AND occurred_at >= ?",
				delivery.BusinessID, serviceKey, "whatsapp_connection", delivery.ConnectionID.String(), periodStart).
			Scan(&used).Error
		if used < setting.ServiceAllowance {
			zero := int64(0)
			_, err := s.RecordUsage(ctx, UsageInput{
				BusinessID: delivery.BusinessID, ServiceKey: serviceKey, Provider: "meta",
				ProviderReference: delivery.ProviderMessageID, Quantity: 1, Unit: "message",
				ProviderCostNanos: &zero, ProviderCurrency: s.cfg.Currency,
				IdempotencyKey:    "wa_" + delivery.ProviderMessageID,
				RelatedEntityType: "whatsapp_connection", RelatedEntityID: delivery.ConnectionID.String(),
				OccurredAt: occurredAt, Metadata: map[string]any{"free_service_allowance": true, "category": category},
			})
			return err
		}
	}
	_, err = s.RecordUsage(ctx, UsageInput{
		BusinessID: delivery.BusinessID, ServiceKey: serviceKey, Provider: "meta",
		ProviderReference: delivery.ProviderMessageID, Category: category,
		CountryCode: setting.CountryCode, Quantity: 1, Unit: "message",
		IdempotencyKey:    "wa_" + delivery.ProviderMessageID,
		RelatedEntityType: "whatsapp_connection", RelatedEntityID: delivery.ConnectionID.String(),
		OccurredAt: occurredAt, Metadata: map[string]any{"category": category, "country_code": setting.CountryCode},
	})
	return err
}
