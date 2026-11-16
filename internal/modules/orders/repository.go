package orders

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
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
	if err := r.db.WithContext(ctx).Create(order).Error; err != nil {
		return fmt.Errorf("create order: %w", err)
	}
	return nil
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

	err := query.Preload("Items").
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

func (r *Repository) UpdateOrder(ctx context.Context, order *Order) error {
	if err := r.db.WithContext(ctx).Save(order).Error; err != nil {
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

func (r *Repository) GetOrderByReferenceOrNumber(ctx context.Context, businessID uuid.UUID, ref string) (*Order, error) {
	var order Order
	query := r.db.WithContext(ctx).Preload("Items").Where("business_id = ?", businessID)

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
