package emailstudio

import (
	"context"
	"errors"
	"fmt"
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

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) DB() *gorm.DB { return r.db }

func (r *Repository) BusinessName(ctx context.Context, businessID uuid.UUID) (string, error) {
	var name string
	err := r.db.WithContext(ctx).Table("businesses").
		Select("name").Where("id = ?", businessID).Take(&name).Error
	if err != nil {
		return "", fmt.Errorf("read business name: %w", err)
	}
	return name, nil
}

// MerchantEmail returns the address a merchant-facing warning should reach.
// A configured low-stock recipient is used first. Otherwise the workspace
// owner wins; any other active member is the fallback.
func (r *Repository) MerchantEmail(ctx context.Context, businessID uuid.UUID) (string, error) {
	var email string
	err := r.db.WithContext(ctx).Table("business_members").
		Select("users.email").
		Joins("JOIN users ON users.id = business_members.user_id AND users.deleted_at IS NULL").
		Where("business_members.business_id = ? AND business_members.status = ? AND business_members.joined_at IS NOT NULL", businessID, "active").
		Order("CASE WHEN business_members.role = 'owner' THEN 0 ELSE 1 END, business_members.created_at ASC").
		Take(&email).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read merchant email: %w", err)
	}
	return strings.TrimSpace(email), nil
}

// ─── Templates ───────────────────────────────────────────────────────────────

func (r *Repository) ListTemplates(ctx context.Context, businessID uuid.UUID, category, search string) ([]Template, error) {
	var list []Template
	query := r.db.WithContext(ctx).Where("business_id = ?", businessID)
	if category != "" && category != "all" {
		query = query.Where("category = ?", category)
	}
	if search != "" {
		query = query.Where("name ILIKE ?", "%"+search+"%")
	}
	if err := query.Order("updated_at DESC").Find(&list).Error; err != nil {
		return nil, fmt.Errorf("list email templates: %w", err)
	}
	return list, nil
}

func (r *Repository) GetTemplate(ctx context.Context, businessID, templateID uuid.UUID) (*Template, error) {
	var template Template
	err := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", templateID, businessID).
		First(&template).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("email template not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get email template: %w", err)
	}
	return &template, nil
}

func (r *Repository) CreateTemplate(ctx context.Context, template *Template) error {
	if template.ID == uuid.Nil {
		template.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(template).Error; err != nil {
		return fmt.Errorf("create email template: %w", err)
	}
	return nil
}

func (r *Repository) SaveTemplate(ctx context.Context, template *Template) error {
	if err := r.db.WithContext(ctx).Save(template).Error; err != nil {
		return fmt.Errorf("save email template: %w", err)
	}
	return nil
}

func (r *Repository) DeleteTemplate(ctx context.Context, businessID, templateID uuid.UUID) error {
	result := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", templateID, businessID).
		Delete(&Template{})
	if result.Error != nil {
		return fmt.Errorf("delete email template: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return apperrors.NotFound(fmt.Errorf("email template not found"))
	}
	return nil
}

func (r *Repository) ClearDefault(ctx context.Context, businessID uuid.UUID, emailType string) error {
	err := r.db.WithContext(ctx).Model(&Template{}).
		Where("business_id = ? AND is_default_for = ?", businessID, emailType).
		Update("is_default_for", nil).Error
	if err != nil {
		return fmt.Errorf("clear default template: %w", err)
	}
	return nil
}

func (r *Repository) CountAutomationsUsing(ctx context.Context, templateID uuid.UUID) (int64, []string, error) {
	var rows []Automation
	if err := r.db.WithContext(ctx).Where("template_id = ?", templateID).Find(&rows).Error; err != nil {
		return 0, nil, fmt.Errorf("count email automations: %w", err)
	}
	events := make([]string, 0, len(rows))
	for _, row := range rows {
		events = append(events, row.EventKey)
	}
	return int64(len(rows)), events, nil
}

func (r *Repository) NextVersion(ctx context.Context, templateID uuid.UUID) (int, error) {
	var latest int
	err := r.db.WithContext(ctx).Model(&TemplateVersion{}).
		Where("template_id = ?", templateID).
		Select("COALESCE(MAX(version), 0)").
		Scan(&latest).Error
	if err != nil {
		return 0, fmt.Errorf("next template version: %w", err)
	}
	return latest + 1, nil
}

func (r *Repository) CreateVersion(ctx context.Context, version *TemplateVersion) error {
	if version.ID == uuid.Nil {
		version.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(version).Error; err != nil {
		return fmt.Errorf("create template version: %w", err)
	}
	return nil
}

func (r *Repository) PublishedVersion(ctx context.Context, templateID uuid.UUID, version int) (*TemplateVersion, error) {
	var row TemplateVersion
	err := r.db.WithContext(ctx).
		Where("template_id = ? AND version = ?", templateID, version).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("published template version not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get template version: %w", err)
	}
	return &row, nil
}

// ─── Settings ────────────────────────────────────────────────────────────────

func (r *Repository) GetSettings(ctx context.Context, businessID uuid.UUID) (*Settings, error) {
	var settings Settings
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row := &Settings{BusinessID: businessID, SocialLinks: models.JSONB(`{}`)}
		if createErr := r.db.WithContext(ctx).
			Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; createErr != nil {
			return nil, fmt.Errorf("create email settings: %w", createErr)
		}
		return r.GetSettings(ctx, businessID)
	}
	if err != nil {
		return nil, fmt.Errorf("get email settings: %w", err)
	}
	return &settings, nil
}

func (r *Repository) SaveSettings(ctx context.Context, settings *Settings) error {
	if settings.SocialLinks == nil {
		settings.SocialLinks = models.JSONB(`{}`)
	}
	settings.UpdatedAt = time.Now().UTC()
	if err := r.db.WithContext(ctx).Save(settings).Error; err != nil {
		return fmt.Errorf("save email settings: %w", err)
	}
	return nil
}

// ─── Automations ─────────────────────────────────────────────────────────────

func (r *Repository) ListAutomations(ctx context.Context, businessID uuid.UUID) ([]Automation, error) {
	var rows []Automation
	if err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list email automations: %w", err)
	}
	return rows, nil
}

func (r *Repository) GetAutomation(ctx context.Context, businessID uuid.UUID, eventKey string) (*Automation, error) {
	var row Automation
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND event_key = ?", businessID, eventKey).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("email automation not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get email automation: %w", err)
	}
	return &row, nil
}

func (r *Repository) UpsertAutomation(ctx context.Context, row *Automation) error {
	if row.ID == uuid.Nil {
		row.ID = uuid.New()
	}
	if row.Conditions == nil {
		row.Conditions = models.JSONB(`{}`)
	}
	row.UpdatedAt = time.Now().UTC()
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "business_id"}, {Name: "event_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "template_id", "subject", "delay_seconds", "conditions", "updated_at"}),
	}).Create(row).Error
	if err != nil {
		return fmt.Errorf("save email automation: %w", err)
	}
	return nil
}

// ─── Sends ───────────────────────────────────────────────────────────────────

func (r *Repository) CreateSendIfAbsent(ctx context.Context, send *Send) (bool, error) {
	if send.ID == uuid.Nil {
		send.ID = uuid.New()
	}
	if send.Variables == nil {
		send.Variables = models.JSONB(`{}`)
	}
	result := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(send)
	if result.Error != nil {
		return false, fmt.Errorf("create email send: %w", result.Error)
	}
	return result.RowsAffected == 1, nil
}

func (r *Repository) MarkSendAccepted(ctx context.Context, sendID uuid.UUID, messageID string) error {
	now := time.Now().UTC()
	err := r.db.WithContext(ctx).Model(&Send{}).Where("id = ?", sendID).Updates(map[string]any{
		"status": "accepted", "provider_message_id": messageID, "accepted_at": now, "error": "",
	}).Error
	if err != nil {
		return fmt.Errorf("mark email accepted: %w", err)
	}
	return nil
}

func (r *Repository) MarkSendFailed(ctx context.Context, sendID uuid.UUID, status, reason string) error {
	now := time.Now().UTC()
	err := r.db.WithContext(ctx).Model(&Send{}).Where("id = ?", sendID).Updates(map[string]any{
		"status": status, "error": reason, "failed_at": now,
	}).Error
	if err != nil {
		return fmt.Errorf("mark email failed: %w", err)
	}
	return nil
}

func (r *Repository) ListSends(ctx context.Context, businessID uuid.UUID, status, templateID, from, to string, limit, offset int) ([]Send, int64, error) {
	query := r.db.WithContext(ctx).Model(&Send{}).Where("business_id = ?", businessID)
	if status != "" && status != "all" {
		query = query.Where("status = ?", status)
	}
	if templateID != "" {
		query = query.Where("template_id = ?", templateID)
	}
	if from != "" {
		query = query.Where("created_at >= ?", from)
	}
	if to != "" {
		query = query.Where("created_at <= ?", to)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count email sends: %w", err)
	}
	var rows []Send
	if err := query.Order("created_at DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list email sends: %w", err)
	}
	return rows, total, nil
}

func (r *Repository) GetSend(ctx context.Context, businessID, sendID uuid.UUID) (*Send, error) {
	var row Send
	err := r.db.WithContext(ctx).Where("id = ? AND business_id = ?", sendID, businessID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("email not found"))
	}
	if err != nil {
		return nil, fmt.Errorf("get email send: %w", err)
	}
	return &row, nil
}

// ─── Purchases ───────────────────────────────────────────────────────────────

func (r *Repository) ListPurchases(ctx context.Context, businessID uuid.UUID) ([]TemplatePurchase, error) {
	var rows []TemplatePurchase
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list template purchases: %w", err)
	}
	return rows, nil
}

func (r *Repository) AddPurchase(ctx context.Context, purchase *TemplatePurchase) error {
	if purchase.ID == uuid.Nil {
		purchase.ID = uuid.New()
	}
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(purchase).Error
	if err != nil {
		return fmt.Errorf("record template purchase: %w", err)
	}
	return nil
}

// ─── Order context ───────────────────────────────────────────────────────────

type orderRow struct {
	ID            uuid.UUID  `gorm:"column:id"`
	OrderNumber   string     `gorm:"column:order_number"`
	Currency      string     `gorm:"column:currency"`
	Subtotal      int64      `gorm:"column:subtotal"`
	Discount      int64      `gorm:"column:discount"`
	DeliveryFee   int64      `gorm:"column:delivery_fee"`
	Total         int64      `gorm:"column:total"`
	PaymentStatus string     `gorm:"column:payment_status"`
	OrderStatus   string     `gorm:"column:order_status"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	CustomerID    *uuid.UUID `gorm:"column:customer_id"`
}

type orderItemRow struct {
	ProductName string `gorm:"column:product_name"`
	VariantName string `gorm:"column:variant_name"`
	Quantity    int    `gorm:"column:quantity"`
	UnitPrice   int64  `gorm:"column:unit_price"`
	Total       int64  `gorm:"column:total"`
}

type customerRow struct {
	FirstName string  `gorm:"column:first_name"`
	LastName  string  `gorm:"column:last_name"`
	Email     *string `gorm:"column:email"`
	Phone     *string `gorm:"column:phone"`
}

type shipmentRow struct {
	Carrier        string `gorm:"column:carrier"`
	TrackingNumber string `gorm:"column:tracking_number"`
	TrackingURL    string `gorm:"column:tracking_url"`
}

// LoadOrderContext reads the facts an order email needs. It is scoped by
// business, so an event can never pull another merchant's order.
func (r *Repository) LoadOrderContext(ctx context.Context, businessID, orderID uuid.UUID) (*OrderEmailContext, error) {
	var order orderRow
	err := r.db.WithContext(ctx).Table("orders").
		Select("id, order_number, currency, subtotal, discount, delivery_fee, total, payment_status, order_status, created_at, customer_id").
		Where("id = ? AND business_id = ?", orderID, businessID).
		Take(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NotFound(fmt.Errorf("order not found for this email"))
	}
	if err != nil {
		return nil, fmt.Errorf("load order for email: %w", err)
	}
	out := &OrderEmailContext{
		OrderID: order.ID, OrderNumber: order.OrderNumber, Currency: order.Currency,
		Subtotal: order.Subtotal, Discount: order.Discount, DeliveryFee: order.DeliveryFee,
		Total: order.Total, PaymentStatus: order.PaymentStatus, OrderStatus: order.OrderStatus,
		CreatedAt: order.CreatedAt,
	}
	var items []orderItemRow
	if err := r.db.WithContext(ctx).Table("order_items").
		Select("product_name, COALESCE(variant_name, '') AS variant_name, quantity, unit_price, total").
		Where("order_id = ?", order.ID).
		Order("created_at ASC").Scan(&items).Error; err != nil {
		return nil, fmt.Errorf("load order items for email: %w", err)
	}
	for _, item := range items {
		out.Items = append(out.Items, OrderItemEmail{
			Name: item.ProductName, Variant: item.VariantName,
			Quantity: item.Quantity, UnitPrice: item.UnitPrice, Total: item.Total,
		})
	}
	if order.CustomerID != nil {
		var customer customerRow
		if err := r.db.WithContext(ctx).Table("customers").
			Select("first_name, last_name, email, phone").
			Where("id = ? AND business_id = ?", *order.CustomerID, businessID).
			Take(&customer).Error; err == nil {
			out.CustomerFirst = customer.FirstName
			out.CustomerLast = customer.LastName
			if customer.Email != nil {
				out.CustomerEmail = strings.TrimSpace(*customer.Email)
			}
			if customer.Phone != nil {
				out.CustomerPhone = strings.TrimSpace(*customer.Phone)
			}
		}
	}
	var shipment shipmentRow
	// Shipments are optional: older orders, manual deliveries and databases
	// without the table must still produce a valid email.
	if err := r.db.WithContext(ctx).Table("shipments").
		Select("provider_slug AS carrier, tracking_number, COALESCE(tracking_url, '') AS tracking_url").
		Where("order_id = ?", order.ID).
		Order("created_at DESC").Limit(1).Scan(&shipment).Error; err == nil {
		out.Carrier = shipment.Carrier
		out.TrackingNumber = shipment.TrackingNumber
		out.TrackingURL = shipment.TrackingURL
	}
	return out, nil
}

// ─── Usage ───────────────────────────────────────────────────────────────────

type UsageTotals struct {
	Sent        int64  `json:"sent"`
	Accepted    int64  `json:"accepted"`
	Failed      int64  `json:"failed"`
	SpendMinor  int64  `json:"spend_minor"`
	Currency    string `json:"currency"`
	PeriodStart string `json:"period_start"`
}

func (r *Repository) UsageTotals(ctx context.Context, businessID uuid.UUID, since time.Time) (UsageTotals, error) {
	// "Sent" means the provider accepted the message. A failed render or a
	// rejected send is history, not delivery, and a dry run never left the
	// building -- counting either here would overstate what the merchant got.
	var totals UsageTotals
	if err := r.db.WithContext(ctx).Model(&Send{}).
		Where("business_id = ? AND created_at >= ? AND dry_run = FALSE", businessID, since).
		Select("COUNT(*) FILTER (WHERE status = 'accepted') AS sent, COUNT(*) FILTER (WHERE status = 'accepted') AS accepted, COUNT(*) FILTER (WHERE status = 'failed') AS failed").
		Scan(&totals).Error; err != nil {
		return totals, fmt.Errorf("count email sends: %w", err)
	}
	// Only settled charges are spend; a reversed or still-pending event is not.
	var spend int64
	var currency string
	err := r.db.WithContext(ctx).Table("usage_events").
		Select("COALESCE(SUM(merchant_charge_minor), 0), COALESCE(MAX(provider_currency), 'NGN')").
		Where("business_id = ? AND service_key = 'email_delivery' AND status = 'settled' AND occurred_at >= ?", businessID, since).
		Row().Scan(&spend, &currency)
	if err != nil {
		return totals, fmt.Errorf("read email usage: %w", err)
	}
	totals.SpendMinor = spend
	totals.Currency = currency
	totals.PeriodStart = since.Format(time.RFC3339)
	return totals, nil
}
