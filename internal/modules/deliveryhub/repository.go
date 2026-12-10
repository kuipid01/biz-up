package deliveryhub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/database/models"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) GetSettings(ctx context.Context, businessID uuid.UUID) (*Settings, error) {
	var settings Settings
	err := r.db.WithContext(ctx).Where("business_id = ?", businessID).First(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get delivery settings: %w", err)
	}
	return &settings, nil
}

func (r *Repository) EnsureSettings(ctx context.Context, businessID uuid.UUID) (*Settings, error) {
	settings, err := r.GetSettings(ctx, businessID)
	if err != nil || settings != nil {
		return settings, err
	}
	created := Settings{BusinessID: businessID}
	if err := r.db.WithContext(ctx).Create(&created).Error; err != nil {
		// A parallel request may have created the row first.
		settings, reloadErr := r.GetSettings(ctx, businessID)
		if reloadErr == nil && settings != nil {
			return settings, nil
		}
		return nil, fmt.Errorf("create delivery settings: %w", err)
	}
	return &created, nil
}

func (r *Repository) UpdateSettings(ctx context.Context, businessID uuid.UUID, updates map[string]any) error {
	updates["updated_at"] = gorm.Expr("NOW()")
	res := r.db.WithContext(ctx).
		Model(&Settings{}).
		Where("business_id = ?", businessID).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("update delivery settings: %w", res.Error)
	}
	return nil
}

func (r *Repository) UpdateStatus(ctx context.Context, businessID uuid.UUID, status Status) error {
	return r.UpdateSettings(ctx, businessID, map[string]any{"status": status})
}

func (r *Repository) MethodConfigs(ctx context.Context, businessID uuid.UUID) (map[Method]models.JSONB, error) {
	var rows []MethodConfig
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list delivery method configs: %w", err)
	}
	out := make(map[Method]models.JSONB, len(rows))
	for _, row := range rows {
		out[row.Method] = row.Config
	}
	return out, nil
}

func (r *Repository) SaveMethodConfig(ctx context.Context, businessID uuid.UUID, method Method, config any) error {
	raw, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("encode delivery method config: %w", err)
	}
	row := MethodConfig{BusinessID: businessID, Method: method, Config: models.JSONB(raw)}
	if err := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "business_id"}, {Name: "method"}},
			DoUpdates: clause.AssignmentColumns([]string{"config", "updated_at"}),
		}).Create(&row).Error; err != nil {
		return fmt.Errorf("save delivery method config: %w", err)
	}
	// Bumping the settings timestamp changes the config version, so old quotes
	// are not reused after a price change.
	return r.UpdateSettings(ctx, businessID, map[string]any{})
}

func (r *Repository) Zones(ctx context.Context, businessID uuid.UUID) ([]Zone, error) {
	var rows []Zone
	if err := r.db.WithContext(ctx).Where("business_id = ?", businessID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list delivery zones: %w", err)
	}
	return rows, nil
}

// ReplaceZones swaps the distance bands in one transaction, so a failed save
// never leaves the store half-priced.
func (r *Repository) ReplaceZones(ctx context.Context, businessID uuid.UUID, zones []Zone) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("business_id = ? AND kind = ?", businessID, "band").Delete(&Zone{}).Error; err != nil {
			return fmt.Errorf("clear delivery zones: %w", err)
		}
		if len(zones) == 0 {
			return nil
		}
		for i := range zones {
			zones[i].BusinessID = businessID
		}
		if err := tx.Create(&zones).Error; err != nil {
			return fmt.Errorf("save delivery zones: %w", err)
		}
		return nil
	})
}

func (r *Repository) BusinessNameAndCurrency(ctx context.Context, businessID uuid.UUID) (string, string, error) {
	var business struct {
		Name     string
		Currency string
	}
	if err := r.db.WithContext(ctx).
		Table("businesses").
		Select("name, currency").
		Where("id = ?", businessID).
		Take(&business).Error; err != nil {
		return "", "", fmt.Errorf("load business for delivery setup: %w", err)
	}
	return business.Name, business.Currency, nil
}

// CreateQuote stores an offered or accepted quote.
func (r *Repository) CreateQuote(ctx context.Context, record *QuoteRecord) error {
	if record.ID == uuid.Nil {
		record.ID = uuid.New()
	}
	if err := r.db.WithContext(ctx).Create(record).Error; err != nil {
		return fmt.Errorf("create delivery quote: %w", err)
	}
	return nil
}

// SupersedeOrderQuotes replaces any live quote for the order with the new one.
func (r *Repository) SupersedeOrderQuotes(ctx context.Context, businessID, orderID, keepID uuid.UUID) error {
	return r.db.WithContext(ctx).
		Model(&QuoteRecord{}).
		Where("business_id = ? AND order_id = ? AND id <> ? AND status IN ('offered', 'accepted')", businessID, orderID, keepID).
		Update("status", "superseded").Error
}

// AttachQuoteToOrder links the accepted quote and sets the order state.
func (r *Repository) AttachQuoteToOrder(ctx context.Context, businessID, orderID, quoteID uuid.UUID, state string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("orders").
			Where("id = ? AND business_id = ?", orderID, businessID).
			Updates(map[string]any{
				"delivery_quote_id": quoteID,
				"delivery_state":    state,
			}).Error; err != nil {
			return fmt.Errorf("attach quote to order: %w", err)
		}
		return nil
	})
}

// SetOrderDeliveryState moves the order's delivery state.
func (r *Repository) SetOrderDeliveryState(ctx context.Context, businessID, orderID uuid.UUID, state string) error {
	return r.db.WithContext(ctx).Table("orders").
		Where("id = ? AND business_id = ?", orderID, businessID).
		Update("delivery_state", state).Error
}

func (r *Repository) ListProviderLinks(ctx context.Context, businessID uuid.UUID) ([]ProviderLink, error) {
	var links []ProviderLink
	err := r.db.WithContext(ctx).
		Where("business_id = ?", businessID).
		Order("priority ASC, created_at ASC").
		Find(&links).Error
	if err != nil {
		return nil, fmt.Errorf("list provider links: %w", err)
	}
	return links, nil
}

func (r *Repository) GetProviderLink(ctx context.Context, businessID uuid.UUID, provider string) (*ProviderLink, error) {
	var link ProviderLink
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND provider = ?", businessID, provider).
		First(&link).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get provider link: %w", err)
	}
	return &link, nil
}

func (r *Repository) SaveProviderLink(ctx context.Context, link *ProviderLink) error {
	if link.ID == uuid.Nil {
		link.ID = uuid.New()
	}
	link.UpdatedAt = time.Now().UTC()
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "business_id"}, {Name: "provider"}},
		DoUpdates: clause.AssignmentColumns([]string{"credentials", "enabled", "markup_type", "markup_value", "priority", "updated_at"}),
	}).Create(link).Error
	if err != nil {
		return fmt.Errorf("save provider link: %w", err)
	}
	return nil
}

func (r *Repository) DeleteProviderLink(ctx context.Context, businessID uuid.UUID, provider string) error {
	return r.db.WithContext(ctx).
		Where("business_id = ? AND provider = ?", businessID, provider).
		Delete(&ProviderLink{}).Error
}

func (r *Repository) SaveProviderHealth(ctx context.Context, businessID uuid.UUID, provider string, results models.JSONB, lastError string, testedAt time.Time) error {
	return r.db.WithContext(ctx).
		Model(&ProviderLink{}).
		Where("business_id = ? AND provider = ?", businessID, provider).
		Updates(map[string]any{
			"recent_results": results,
			"last_error":     lastError,
			"last_tested_at": testedAt,
			"updated_at":     gorm.Expr("NOW()"),
		}).Error
}

// Analytics counts quotes and failed dispatches since a point in time.
func (r *Repository) Analytics(ctx context.Context, businessID uuid.UUID, since time.Time) (int64, int64, int64, int64, error) {
	var quotes, accepted int64
	if err := r.db.WithContext(ctx).Model(&QuoteRecord{}).
		Where("business_id = ? AND created_at >= ?", businessID, since).
		Count(&quotes).Error; err != nil {
		return 0, 0, 0, 0, fmt.Errorf("count quotes: %w", err)
	}
	if err := r.db.WithContext(ctx).Model(&QuoteRecord{}).
		Where("business_id = ? AND created_at >= ? AND status = 'accepted'", businessID, since).
		Count(&accepted).Error; err != nil {
		return 0, 0, 0, 0, fmt.Errorf("count accepted quotes: %w", err)
	}
	var average float64
	if err := r.db.WithContext(ctx).Model(&QuoteRecord{}).
		Where("business_id = ? AND created_at >= ? AND status = 'accepted'", businessID, since).
		Select("COALESCE(AVG(fee_minor), 0)").Scan(&average).Error; err != nil {
		return 0, 0, 0, 0, fmt.Errorf("average fee: %w", err)
	}
	var failed int64
	if err := r.db.WithContext(ctx).Table("orders").
		Where("business_id = ? AND delivery_state = 'dispatch_failed'", businessID).
		Count(&failed).Error; err != nil {
		return 0, 0, 0, 0, fmt.Errorf("count dispatch failures: %w", err)
	}
	return quotes, accepted, int64(average), failed, nil
}

// ExpireQuotes sweeps every unaccepted quote whose time has passed.
func (r *Repository) ExpireQuotes(ctx context.Context, businessID uuid.UUID) error {
	return r.db.WithContext(ctx).
		Model(&QuoteRecord{}).
		Where("business_id = ? AND status = 'offered' AND expires_at < NOW()", businessID).
		Update("status", "expired").Error
}

// LiveQuoteForOrder finds an unexpired quote with the same inputs.
func (r *Repository) LiveQuoteForOrder(ctx context.Context, businessID, orderID uuid.UUID, hash string) (*QuoteRecord, error) {
	var record QuoteRecord
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND order_id = ? AND inputs_hash = ? AND status IN ('offered', 'accepted') AND expires_at > NOW()",
			businessID, orderID, hash).
		Order("created_at DESC").
		First(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find live quote: %w", err)
	}
	return &record, nil
}

// ExpiredQuoteForOrder reports whether the order held this exact quote after
// its expiry. The caller refuses it instead of silently re-pricing.
func (r *Repository) ExpiredQuoteForOrder(ctx context.Context, businessID, orderID uuid.UUID, hash string) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&QuoteRecord{}).
		Where("business_id = ? AND order_id = ? AND inputs_hash = ? AND expires_at <= NOW()",
			businessID, orderID, hash).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check expired quote: %w", err)
	}
	return count > 0, nil
}

// SupersedeOfferedQuotes closes every quote the order did not accept.
func (r *Repository) SupersedeOfferedQuotes(ctx context.Context, businessID, orderID uuid.UUID) error {
	return r.db.WithContext(ctx).
		Model(&QuoteRecord{}).
		Where("business_id = ? AND order_id = ? AND status = 'offered'", businessID, orderID).
		Update("status", "superseded").Error
}

// AcceptQuoteRecord marks one stored quote accepted and links it to the order.
func (r *Repository) AcceptQuoteRecord(ctx context.Context, businessID, orderID, quoteID uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&QuoteRecord{}).
			Where("id = ? AND business_id = ? AND status IN ('offered', 'accepted') AND expires_at > NOW()", quoteID, businessID).
			Update("status", "accepted")
		if res.Error != nil {
			return fmt.Errorf("accept quote: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("quote is expired or already closed")
		}
		return r.AttachQuoteToOrder(ctx, businessID, orderID, quoteID, "awaiting_payment")
	})
}

// AcceptedProviderQuoteForOrder returns the paid order's accepted quote.
func (r *Repository) AcceptedProviderQuoteForOrder(ctx context.Context, businessID, orderID uuid.UUID) (*QuoteRecord, error) {
	var record QuoteRecord
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND order_id = ? AND status = 'accepted'", businessID, orderID).
		Order("created_at DESC").
		First(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load accepted quote: %w", err)
	}
	return &record, nil
}

// OrderNumber returns the customer-facing reference used with a provider.
func (r *Repository) OrderNumber(ctx context.Context, businessID, orderID uuid.UUID) (string, error) {
	var row struct{ OrderNumber string }
	err := r.db.WithContext(ctx).Table("orders").
		Select("order_number").
		Where("id = ? AND business_id = ?", orderID, businessID).
		Take(&row).Error
	if err != nil {
		return "", fmt.Errorf("load order number: %w", err)
	}
	return row.OrderNumber, nil
}

// ProviderBookingState reads the delivery job's provider columns.
func (r *Repository) ProviderBookingState(ctx context.Context, businessID, orderID uuid.UUID) (provider, reference, status string, err error) {
	var row struct {
		Provider string
		Ref      string
		Status   string
	}
	err = r.db.WithContext(ctx).Table("order_deliveries").
		Select("COALESCE(provider,'') provider, COALESCE(provider_booking_ref,'') ref, COALESCE(provider_status,'') status").
		Where("business_id = ? AND order_id = ?", businessID, orderID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", fmt.Errorf("load provider booking state: %w", err)
	}
	return row.Provider, row.Ref, row.Status, nil
}

// SaveProviderBooking records the provider reference on the delivery job.
func (r *Repository) SaveProviderBooking(ctx context.Context, businessID, orderID uuid.UUID, provider, reference, status string) error {
	return r.db.WithContext(ctx).Table("order_deliveries").
		Where("business_id = ? AND order_id = ?", businessID, orderID).
		Updates(map[string]any{
			"provider":             provider,
			"provider_booking_ref": reference,
			"provider_status":      status,
		}).Error
}

func (r *Repository) GetProviderLinkByID(ctx context.Context, linkID uuid.UUID) (*ProviderLink, error) {
	var link ProviderLink
	err := r.db.WithContext(ctx).Where("id = ?", linkID).First(&link).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get provider link: %w", err)
	}
	return &link, nil
}

// InsertProviderEvent returns false when this event was already stored.
func (r *Repository) InsertProviderEvent(ctx context.Context, record *ProviderEventRecord) (bool, error) {
	if record.ID == uuid.Nil {
		record.ID = uuid.New()
	}
	res := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "link_id"}, {Name: "provider_ref"}, {Name: "event_type"}},
		DoNothing: true,
	}).Create(record)
	if res.Error != nil {
		return false, fmt.Errorf("store provider event: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// DeliveryByProviderRef finds the job booked under a provider reference.
func (r *Repository) DeliveryByProviderRef(ctx context.Context, businessID uuid.UUID, reference string) (uuid.UUID, string, error) {
	var row struct {
		ID     uuid.UUID
		Status string
	}
	err := r.db.WithContext(ctx).Table("order_deliveries").
		Select("id, status").
		Where("business_id = ? AND provider_booking_ref = ? AND provider_booking_ref <> ''", businessID, reference).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, "", nil
	}
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("find provider delivery: %w", err)
	}
	return row.ID, row.Status, nil
}

// ApplyProviderDeliveryStatus moves the job and writes one delivery event.
func (r *Repository) ApplyProviderDeliveryStatus(ctx context.Context, businessID, deliveryID uuid.UUID, previous, status, providerStatus, note string) error {
	updates := map[string]any{
		"status":          status,
		"provider_status": providerStatus,
		"updated_at":      gorm.Expr("NOW()"),
	}
	switch status {
	case "assigned":
		updates["assigned_at"] = gorm.Expr("NOW()")
	case "picked_up":
		updates["picked_up_at"] = gorm.Expr("NOW()")
	case "in_transit":
		updates["in_transit_at"] = gorm.Expr("NOW()")
	case "delivered":
		updates["delivered_at"] = gorm.Expr("NOW()")
	case "failed":
		updates["failed_at"] = gorm.Expr("NOW()")
	case "cancelled":
		updates["cancelled_at"] = gorm.Expr("NOW()")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("order_deliveries").
			Where("id = ? AND business_id = ?", deliveryID, businessID).
			Updates(updates).Error; err != nil {
			return fmt.Errorf("update provider delivery: %w", err)
		}
		return tx.Exec(`INSERT INTO delivery_events (delivery_id, business_id, previous_status, new_status, event_type, actor_type, note)
			VALUES (?, ?, ?, ?, 'provider', 'system', ?)`, deliveryID, businessID, previous, status, note).Error
	})
}

// LiveOfferedQuote finds an unexpired quote that is not tied to an order yet.
func (r *Repository) LiveOfferedQuote(ctx context.Context, businessID uuid.UUID, hash string) (*QuoteRecord, error) {
	var record QuoteRecord
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND order_id IS NULL AND status = 'offered' AND inputs_hash = ? AND expires_at > NOW()", businessID, hash).
		Order("created_at DESC").
		First(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find offered quote: %w", err)
	}
	return &record, nil
}

func (r *Repository) ExpiredOfferedQuote(ctx context.Context, businessID uuid.UUID, hash string) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&QuoteRecord{}).
		Where("business_id = ? AND order_id IS NULL AND inputs_hash = ? AND expires_at <= NOW()", businessID, hash).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("check expired offered quote: %w", err)
	}
	return count > 0, nil
}

func (r *Repository) SupersedeOfferedQuotesForContext(ctx context.Context, businessID uuid.UUID, contextKey string) error {
	return r.db.WithContext(ctx).
		Model(&QuoteRecord{}).
		Where("business_id = ? AND order_id IS NULL AND status = 'offered' AND context_key = ?", businessID, contextKey).
		Update("status", "superseded").Error
}

// AttachOfferedQuote links a quote that was offered before the order existed.
func (r *Repository) AttachOfferedQuote(ctx context.Context, businessID, orderID, quoteID uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&QuoteRecord{}).
			Where("id = ? AND business_id = ? AND order_id IS NULL AND status = 'offered' AND expires_at > NOW()", quoteID, businessID).
			Updates(map[string]any{"order_id": orderID, "status": "accepted"})
		if res.Error != nil {
			return fmt.Errorf("accept offered quote: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("quote is expired or already closed")
		}
		return r.AttachQuoteToOrder(ctx, businessID, orderID, quoteID, "awaiting_payment")
	})
}
