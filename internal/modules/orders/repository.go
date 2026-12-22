package orders

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/platform/dbtx"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) CreateOrder(ctx context.Context, order *Order) error {
	if order.ID == uuid.Nil {
		order.ID = uuid.New()
	}
	for i := range order.Items {
		if order.Items[i].ID == uuid.Nil {
			order.Items[i].ID = uuid.New()
		}
		order.Items[i].OrderID = order.ID
	}
	db := dbtx.DB(ctx, r.db)
	if db == nil {
		return fmt.Errorf("order database is not configured")
	}
	if err := db.Create(order).Error; err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	return nil
}

// SetStockDeducted records whether an order's tracked stock has been removed.
func (r *Repository) SetStockDeducted(ctx context.Context, businessID, orderID uuid.UUID, deducted bool) error {
	result := r.db.WithContext(ctx).
		Model(&Order{}).
		Where("id = ? AND business_id = ?", orderID, businessID).
		Update("stock_deducted", deducted)
	if result.Error != nil {
		return fmt.Errorf("update order stock flag: %w", result.Error)
	}
	return nil
}

// ListExpiredUnpaidOrders returns unpaid orders still holding deducted stock
// that are older than the reservation cutoff.
func (r *Repository) ListExpiredUnpaidOrders(ctx context.Context, cutoff time.Time, limit int) ([]Order, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var orders []Order
	err := r.db.WithContext(ctx).
		Preload("Items").
		Where("payment_status = ? AND stock_deducted = ? AND order_status <> ? AND created_at < ?", PaymentStatusPending, true, OrderStatusCancelled, cutoff).
		Order("created_at ASC").Limit(limit).Find(&orders).Error
	if err != nil {
		return nil, fmt.Errorf("list expired unpaid orders: %w", err)
	}
	return orders, nil
}

// ReplaceOrderItems swaps every line item on an order and persists the
// recomputed amounts in one transaction.
func (r *Repository) ReplaceOrderItems(ctx context.Context, order *Order) error {
	if order == nil || order.ID == uuid.Nil {
		return fmt.Errorf("replace order items: order is required")
	}
	for i := range order.Items {
		if order.Items[i].ID == uuid.Nil {
			order.Items[i].ID = uuid.New()
		}
		order.Items[i].OrderID = order.ID
	}

	db := dbtx.DB(ctx, r.db)
	if db == nil {
		return fmt.Errorf("order database is not configured")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("order_id = ?", order.ID).Delete(&OrderItem{}).Error; err != nil {
			return fmt.Errorf("clear order items: %w", err)
		}
		if len(order.Items) > 0 {
			if err := tx.Create(&order.Items).Error; err != nil {
				return fmt.Errorf("create order items: %w", err)
			}
		}
		updates := map[string]any{
			"currency":     order.Currency,
			"subtotal":     order.Subtotal,
			"discount":     order.Discount,
			"delivery_fee": order.DeliveryFee,
			"tax":          order.Tax,
			"total":        order.Total,
		}
		if err := tx.Model(&Order{}).
			Where("id = ? AND business_id = ?", order.ID, order.BusinessID).
			Updates(updates).Error; err != nil {
			return fmt.Errorf("update order totals: %w", err)
		}
		return nil
	})
}

func (r *Repository) ListOrders(ctx context.Context, businessID uuid.UUID, filter OrderListFilter) ([]Order, int64, error) {
	var orders []Order
	var total int64

	query := r.db.WithContext(ctx).Model(&Order{}).Where("business_id = ?", businessID)
	if filter.OrderStatus != "" {
		query = query.Where("order_status = ?", filter.OrderStatus)
	}
	if filter.PaymentStatus != "" {
		query = query.Where("payment_status = ?", filter.PaymentStatus)
	}
	if filter.CustomerID != nil && *filter.CustomerID != uuid.Nil {
		query = query.Where("customer_id = ?", *filter.CustomerID)
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + search + "%"
		query = query.Where(`order_number ILIKE ? OR customer_id IN (
			SELECT id FROM customers WHERE business_id = ? AND (
				first_name ILIKE ? OR last_name ILIKE ? OR (first_name || ' ' || last_name) ILIKE ? OR email ILIKE ? OR phone ILIKE ?
			)
		) OR EXISTS (
			SELECT 1 FROM order_items WHERE order_items.order_id = orders.id AND order_items.product_name ILIKE ?
		)`, pattern, businessID, pattern, pattern, pattern, pattern, pattern, pattern)
	}

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count orders: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	err := query.Preload("Items").Preload("Customer").
		Order("created_at DESC").
		Limit(limit).
		Offset(filter.Offset).
		Find(&orders).Error
	if err != nil {
		return nil, 0, fmt.Errorf("list orders: %w", err)
	}
	return orders, total, nil
}

func (r *Repository) OrderStats(ctx context.Context, businessID uuid.UUID) (OrderListStats, error) {
	var stats OrderListStats
	err := r.db.WithContext(ctx).Model(&Order{}).
		Select(`COUNT(*) AS total,
			COALESCE(SUM(CASE WHEN payment_status = 'pending' THEN 1 ELSE 0 END), 0) AS pending_payment,
			COALESCE(SUM(CASE WHEN payment_status = 'paid' THEN 1 ELSE 0 END), 0) AS paid,
			COALESCE(SUM(total), 0) AS total_value`).
		Where("business_id = ?", businessID).Scan(&stats).Error
	if err != nil {
		return stats, fmt.Errorf("order stats: %w", err)
	}
	return stats, nil
}

func (r *Repository) GetOrderByID(ctx context.Context, businessID, orderID uuid.UUID) (*Order, error) {
	var order Order
	err := r.db.WithContext(ctx).
		Preload("Items").
		Preload("Customer").
		Where("id = ? AND business_id = ?", orderID, businessID).
		First(&order).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("get order: %w", err)
	}
	return &order, nil
}

// GetOrderByIDForUpdate loads one order and locks its row until the caller's
// transaction ends. Read-modify-write updates use it so two concurrent writers
// cannot lose items, totals or status changes.
func (r *Repository) GetOrderByIDForUpdate(ctx context.Context, businessID, orderID uuid.UUID) (*Order, error) {
	db := dbtx.DB(ctx, r.db)
	if db == nil {
		return nil, fmt.Errorf("order database is not configured")
	}
	var order Order
	err := db.Clauses(clause.Locking{Strength: "UPDATE"}).
		Preload("Items").
		Preload("Customer").
		Where("id = ? AND business_id = ?", orderID, businessID).
		First(&order).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("get order for update: %w", err)
	}
	return &order, nil
}

func (r *Repository) UpdateOrder(ctx context.Context, order *Order) error {
	// Read paths preload the linked customer for display. Save must never
	// write that association back (GORM would upsert the stale copy and could
	// clobber the customer's current name), so clear it before saving and
	// restore it afterwards for the caller's response.
	customer := order.Customer
	order.Customer = nil
	if customer != nil && order.CustomerID == nil {
		order.CustomerID = &customer.ID
	}
	db := dbtx.DB(ctx, r.db)
	if db == nil {
		return fmt.Errorf("order database is not configured")
	}
	err := db.Save(order).Error
	order.Customer = customer
	if err != nil {
		return fmt.Errorf("update order: %w", err)
	}
	return nil
}

func (r *Repository) ListOrdersByCustomer(ctx context.Context, businessID, customerID uuid.UUID, limit, offset int) ([]Order, int64, error) {
	return r.ListOrders(ctx, businessID, OrderListFilter{
		Limit:      limit,
		Offset:     offset,
		CustomerID: &customerID,
	})
}

func (r *Repository) DeleteOrder(ctx context.Context, businessID, orderID uuid.UUID) error {
	result := r.db.WithContext(ctx).
		Where("id = ? AND business_id = ?", orderID, businessID).
		Delete(&Order{})
	if result.Error != nil {
		return fmt.Errorf("delete order: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// ClaimOrderPaid atomically transitions an order from unpaid to paid. A second
// concurrent callback sees RowsAffected == 0 and must not emit another event.
func (r *Repository) ClaimOrderPaid(ctx context.Context, orderID, businessID uuid.UUID, paidAt time.Time) (bool, error) {
	db := dbtx.DB(ctx, r.db)
	result := db.
		Model(&Order{}).
		Where("id = ? AND business_id = ? AND payment_status != ?", orderID, businessID, PaymentStatusPaid).
		Updates(map[string]any{
			"payment_status": PaymentStatusPaid,
			"paid_at":        paidAt,
			"order_status":   gorm.Expr("CASE WHEN order_status = ? THEN ? ELSE order_status END", OrderStatusPending, OrderStatusProcessing),
		})
	if result.Error != nil {
		return false, fmt.Errorf("claim order paid: %w", result.Error)
	}
	return result.RowsAffected == 1, nil
}

func (r *Repository) GetOrderByReferenceOrNumber(ctx context.Context, businessID uuid.UUID, ref string) (*Order, error) {
	var order Order
	query := r.db.WithContext(ctx).Preload("Items").Preload("Customer").Where("business_id = ?", businessID)

	if id, err := uuid.Parse(ref); err == nil {
		query = query.Where("id = ? OR order_number = ?", id, ref)
	} else {
		query = query.Where("order_number = ?", ref)
	}

	if err := query.First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, fmt.Errorf("get order by ref: %w", err)
	}
	return &order, nil
}

// CreateProgressMedia inserts one store progress photo or video on an order.
func (r *Repository) CreateProgressMedia(ctx context.Context, row *OrderProgressMedia) error {
	if err := r.db.WithContext(ctx).Create(row).Error; err != nil {
		return fmt.Errorf("create order progress media: %w", err)
	}
	return nil
}

// ListProgressMedia returns one order's progress media, oldest first, so the
// customer page shows the work in the order it happened.
func (r *Repository) ListProgressMedia(ctx context.Context, businessID, orderID uuid.UUID) ([]OrderProgressMedia, error) {
	var rows []OrderProgressMedia
	err := r.db.WithContext(ctx).
		Where("business_id = ? AND order_id = ?", businessID, orderID).
		Order("created_at ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list order progress media: %w", err)
	}
	return rows, nil
}

// UpdateDeliveryState records where the order is in the delivery flow.
func (r *Repository) UpdateDeliveryState(ctx context.Context, businessID, orderID uuid.UUID, state string) error {
	result := r.db.WithContext(ctx).
		Model(&Order{}).
		Where("id = ? AND business_id = ?", orderID, businessID).
		Update("delivery_state", state)
	if result.Error != nil {
		return fmt.Errorf("update delivery state: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
