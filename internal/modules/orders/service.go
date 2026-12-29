package orders

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	catalogueservice "github.com/kuipid01/bizup/internal/modules/catalogue/service"
	"github.com/kuipid01/bizup/internal/platform/dbtx"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

// EventSink receives committed order lifecycle facts. It is implemented by the
// automation workflow service; keeping it as an interface avoids a package
// cycle and lets the orders module be tested without automations.
type EventSink interface {
	EmitOrderEvent(ctx context.Context, businessID uuid.UUID, eventType string, data map[string]any) error
}

// DeliveryCanceller is implemented by the deliveries service. Cancelling an
// order must also cancel its delivery; the interface keeps the orders module
// independent of the deliveries repository.
type DeliveryCanceller interface {
	CancelForOrder(ctx context.Context, businessID, orderID uuid.UUID) error
}

// DeliveryFeeUpdater keeps a rider's fee in sync when a merchant edits the
// delivery fee after the delivery was created.
type DeliveryFeeUpdater interface {
	UpdateFeeForOrder(ctx context.Context, businessID, orderID uuid.UUID, feeMinor int64) error
}

// ProgressNotifier posts a server-composed WhatsApp message with the order
// page link when the store adds progress media. It is implemented by the
// conversations service; keeping it as an interface avoids a package cycle.
// A nil notifier (tests, bots) simply skips the customer message.
type ProgressNotifier interface {
	NotifyProgressMedia(ctx context.Context, businessID, orderID, mediaID uuid.UUID, kind, caption string) error
}

// StockDeductor removes, returns and adjusts tracked catalogue stock for an
// order. The catalogue service implements it; keeping it as an interface
// avoids a hard dependency in tests that construct an order service without a
// catalogue.
type StockDeductor interface {
	ValidateOrderStock(ctx context.Context, businessID uuid.UUID, lines []catalogueservice.StockLine) error
	ValidateReplaceOrderStock(ctx context.Context, businessID uuid.UUID, previous, next []catalogueservice.StockLine) error
	DeductForOrder(ctx context.Context, businessID, orderID uuid.UUID, lines []catalogueservice.StockLine) error
	RestoreForOrder(ctx context.Context, businessID, orderID uuid.UUID, lines []catalogueservice.StockLine, reason string) error
	ReplaceOrderStock(ctx context.Context, businessID, orderID uuid.UUID, previous, next []catalogueservice.StockLine) error
}

// StockReservationTTL is how long an unpaid order keeps its stock reserved
// before the background sweeper cancels it and releases the units.
const StockReservationTTL = 24 * time.Hour

type Service struct {
	repo               *Repository
	sink               EventSink
	stock              StockDeductor
	deliveryCanceller  DeliveryCanceller
	deliveryFeeUpdater DeliveryFeeUpdater
	progressNotifier   ProgressNotifier
	logger             *slog.Logger
}

func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

// SetLogger attaches a structured logger for order events.
func (s *Service) SetLogger(logger *slog.Logger) {
	s.logger = logger
}

// SetEventSink enables order lifecycle events. It must be called once during
// application wiring, before orders are created.
func (s *Service) SetEventSink(sink EventSink) {
	s.sink = sink
}

func (s *Service) SetStockDeductor(stock StockDeductor) {
	s.stock = stock
}

func (s *Service) SetDeliveryCanceller(canceller DeliveryCanceller) {
	s.deliveryCanceller = canceller
}

func (s *Service) SetDeliveryFeeUpdater(updater DeliveryFeeUpdater) {
	s.deliveryFeeUpdater = updater
}

// SetProgressNotifier wires the customer message sent when the store posts a
// progress photo or video. It must be called once during application wiring.
func (s *Service) SetProgressNotifier(notifier ProgressNotifier) {
	s.progressNotifier = notifier
}

func (s *Service) emit(ctx context.Context, businessID uuid.UUID, eventType string, order *Order) error {
	if s.sink == nil || order == nil {
		return nil
	}
	log := s.logger
	if log == nil {
		log = slog.Default()
	}
	if observability.HasLogger(ctx) {
		log = observability.FromContext(ctx)
	}
	log.Info("order lifecycle event emitted",
		"module", "orders",
		"business_id", businessID,
		"event_type", eventType,
		"order_id", order.ID,
		"order_number", order.OrderNumber,
		"total_minor", order.Total,
		"payment_status", string(order.PaymentStatus),
		"order_status", string(order.OrderStatus),
	)
	data := map[string]any{"order": orderEventData(order)}
	return s.sink.EmitOrderEvent(ctx, businessID, eventType, data)
}

func orderEventData(order *Order) map[string]any {
	data := map[string]any{
		"id":                 order.ID.String(),
		"order_number":       order.OrderNumber,
		"total_minor":        order.Total,
		"subtotal_minor":     order.Subtotal,
		"discount":           order.Discount,
		"currency":           order.Currency,
		"payment_status":     string(order.PaymentStatus),
		"order_status":       string(order.OrderStatus),
		"fulfillment_status": string(order.FulfillmentStatus),
		"source":             order.Source,
		"item_count":         len(order.Items),
	}
	if order.CustomerID != nil {
		data["customer_id"] = order.CustomerID.String()
	}
	if order.BusinessID != uuid.Nil {
		data["business_id"] = order.BusinessID.String()
	}

	return data
}

func (s *Service) CreateOrder(ctx context.Context, businessID uuid.UUID, dto CreateOrderDTO) (*Order, error) {
	if businessID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	if len(dto.Items) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("order must have at least one item"))
	}

	orderNumber := strings.TrimSpace(dto.OrderNumber)
	if orderNumber == "" {
		orderNumber = generateOrderNumber()
	}

	currency := strings.ToUpper(strings.TrimSpace(dto.Currency))
	if currency == "" {
		currency = "NGN"
	}

	items, subtotal, err := buildOrderItems(dto.Items)
	if err != nil {
		return nil, err
	}

	total := subtotal - dto.Discount + dto.DeliveryFee + dto.Tax
	if total < 0 {
		total = 0
	}

	source := strings.TrimSpace(dto.Source)
	if source == "" {
		source = "manual"
	}

	order := &Order{
		ID:                uuid.New(),
		BusinessID:        businessID,
		CustomerID:        dto.CustomerID,
		OrderNumber:       orderNumber,
		Currency:          currency,
		Subtotal:          subtotal,
		Discount:          dto.Discount,
		DeliveryFee:       dto.DeliveryFee,
		Tax:               dto.Tax,
		Total:             total,
		PaymentStatus:     PaymentStatusPending,
		PaymentMethod:     strings.ToLower(strings.TrimSpace(dto.PaymentMethod)),
		FulfillmentStatus: FulfillmentStatusUnfulfilled,
		OrderStatus:       OrderStatusPending,
		Source:            source,
		ConversationID:    dto.ConversationID,
		Items:             items,
	}

	// Stock validation, deduction, the order insert and the created event run in
	// one transaction. A crash or failure can no longer leave stock deducted
	// with no order: the transaction rolls back both together.
	err = dbtx.Transaction(ctx, s.repo.db, func(txCtx context.Context) error {
		if s.stock != nil {
			lines := stockLines(order.Items)
			if len(lines) > 0 {
				if err := s.stock.ValidateOrderStock(txCtx, businessID, lines); err != nil {
					return err
				}
				if err := s.stock.DeductForOrder(txCtx, businessID, order.ID, lines); err != nil {
					return err
				}
				order.StockDeducted = true
			}
		}
		if err := s.repo.CreateOrder(txCtx, order); err != nil {
			return err
		}
		return s.emit(txCtx, businessID, "order.created", order)
	})
	if err != nil {
		order.StockDeducted = false
		return nil, err
	}
	return order, nil
}

// stockLines turns order items into stock lines, skipping items that have no
// catalogue variant.
func stockLines(items []OrderItem) []catalogueservice.StockLine {
	lines := make([]catalogueservice.StockLine, 0, len(items))
	for _, item := range items {
		if item.VariantID == nil || *item.VariantID == uuid.Nil || item.Quantity <= 0 {
			continue
		}
		lines = append(lines, catalogueservice.StockLine{VariantID: *item.VariantID, Quantity: item.Quantity})
	}
	return lines
}

func (s *Service) logStockError(message string, businessID, orderID uuid.UUID, err error) {
	log := s.logger
	if log == nil {
		log = slog.Default()
	}
	log.Warn(message, "module", "orders", "business_id", businessID,
		"order_id", orderID, "error", err)
}

// deductStock removes ordered quantities from tracked variants. A failure is
// logged but never undoes a saved order; the order remains the customer's
// record and the next stock change still applies to the stored quantity.
func (s *Service) deductStock(ctx context.Context, businessID uuid.UUID, order *Order) {
	if s.stock == nil || order == nil || order.StockDeducted {
		return
	}
	lines := stockLines(order.Items)
	if len(lines) == 0 {
		return
	}
	if err := s.stock.DeductForOrder(ctx, businessID, order.ID, lines); err != nil {
		s.logStockError("ordered stock could not be deducted", businessID, order.ID, err)
		return
	}
	order.StockDeducted = true
	if s.repo != nil {
		if err := s.repo.SetStockDeducted(ctx, businessID, order.ID, true); err != nil {
			s.logStockError("order stock flag could not be saved", businessID, order.ID, err)
		}
	}
}

// restoreStock returns tracked stock when an order is cancelled or refunded.
// The saved flag makes the restore happen once, even when both statuses are
// set or an update repeats.
func (s *Service) restoreStock(ctx context.Context, businessID uuid.UUID, order *Order) {
	if s.stock == nil || order == nil || !order.StockDeducted {
		return
	}
	lines := stockLines(order.Items)
	reason := "order_cancelled"
	if order.PaymentStatus == PaymentStatusRefunded {
		reason = "order_refunded"
	}
	if len(lines) > 0 {
		if err := s.stock.RestoreForOrder(ctx, businessID, order.ID, lines, reason); err != nil {
			s.logStockError("ordered stock could not be restored", businessID, order.ID, err)
			return
		}
	}
	order.StockDeducted = false
	if s.repo != nil {
		if err := s.repo.SetStockDeducted(ctx, businessID, order.ID, false); err != nil {
			s.logStockError("order stock flag could not be cleared", businessID, order.ID, err)
		}
	}
}

// ReleaseExpiredStockReservations cancels unpaid orders older than olderThan
// so their deducted stock is returned to the catalogue.
func (s *Service) ReleaseExpiredStockReservations(ctx context.Context, olderThan time.Time) (int, error) {
	orders, err := s.repo.ListExpiredUnpaidOrders(ctx, olderThan, 50)
	if err != nil {
		return 0, err
	}
	released := 0
	for index := range orders {
		order := &orders[index]
		if _, err := s.CancelOrder(ctx, order.BusinessID, order.ID); err != nil {
			s.logStockError("expired unpaid order could not be cancelled", order.BusinessID, order.ID, err)
			continue
		}
		released++
	}
	return released, nil
}

// UpdatePendingOrderItems replaces the items of an unpaid order and recomputes
// its totals. It is used when a WhatsApp customer changes the cart after an
// order was created but before paying.
// The payment method rides along, because a customer can switch between bank
// transfer and cash on delivery while the order is still unpaid.
func (s *Service) UpdatePendingOrderItems(ctx context.Context, businessID, orderID uuid.UUID, items []CreateOrderItemDTO, discount, deliveryFee, tax int64, paymentMethod string) (*Order, error) {
	if len(items) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("order must have at least one item"))
	}
	built, subtotal, err := buildOrderItems(items)
	if err != nil {
		return nil, err
	}

	// Lock the order row for the whole read-modify-write so two concurrent
	// updates (web checkout vs assistant turn) cannot lose items or totals.
	var order *Order
	var previousItems []OrderItem
	err = dbtx.Transaction(ctx, s.repo.db, func(txCtx context.Context) error {
		loaded, err := s.repo.GetOrderByIDForUpdate(txCtx, businessID, orderID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("order not found"))
			}
			return err
		}
		if loaded.PaymentStatus != PaymentStatusPending {
			return apperrors.Invalid(fmt.Errorf("only unpaid orders can be updated"))
		}
		if loaded.OrderStatus == OrderStatusCancelled {
			return apperrors.Invalid(fmt.Errorf("cancelled orders cannot be updated"))
		}

		previousItems = append([]OrderItem(nil), loaded.Items...)
		if s.stock != nil && loaded.StockDeducted {
			if err := s.stock.ValidateReplaceOrderStock(txCtx, businessID, stockLines(previousItems), stockLines(built)); err != nil {
				return err
			}
		}
		loaded.Items = built
		loaded.Subtotal = subtotal
		loaded.Discount = discount
		loaded.DeliveryFee = deliveryFee
		loaded.Tax = tax
		total := subtotal - discount + deliveryFee + tax
		if total < 0 {
			total = 0
		}
		loaded.Total = total
		if method := strings.ToLower(strings.TrimSpace(paymentMethod)); method != "" {
			loaded.PaymentMethod = method
		}
		if err := s.repo.ReplaceOrderItems(txCtx, loaded); err != nil {
			return err
		}
		if s.stock != nil && loaded.StockDeducted {
			if err := s.stock.ReplaceOrderStock(
				txCtx,
				businessID,
				loaded.ID,
				stockLines(previousItems),
				stockLines(loaded.Items),
			); err != nil {
				return err
			}
		}
		order = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return order, nil
}

func buildOrderItems(items []CreateOrderItemDTO) ([]OrderItem, int64, error) {
	built := make([]OrderItem, 0, len(items))
	var subtotal int64
	for _, it := range items {
		if strings.TrimSpace(it.ProductName) == "" {
			return nil, 0, apperrors.Invalid(fmt.Errorf("product_name is required for each item"))
		}
		qty := it.Quantity
		if qty <= 0 {
			qty = 1
		}
		itemTotal := int64(qty) * it.UnitPrice
		subtotal += itemTotal

		built = append(built, OrderItem{
			ProductID:   it.ProductID,
			VariantID:   it.VariantID,
			ProductName: strings.TrimSpace(it.ProductName),
			SKU:         it.SKU,
			VariantName: it.VariantName,
			Quantity:    qty,
			UnitPrice:   it.UnitPrice,
			Total:       itemTotal,
		})
	}
	return built, subtotal, nil
}

func (s *Service) ListOrders(ctx context.Context, businessID uuid.UUID, filter OrderListFilter) ([]Order, int64, error) {
	if businessID == uuid.Nil {
		return nil, 0, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	return s.repo.ListOrders(ctx, businessID, filter)
}

func (s *Service) OrderStats(ctx context.Context, businessID uuid.UUID) (OrderListStats, error) {
	if businessID == uuid.Nil {
		return OrderListStats{}, apperrors.Invalid(fmt.Errorf("business_id is required"))
	}
	return s.repo.OrderStats(ctx, businessID)
}

func (s *Service) GetOrder(ctx context.Context, businessID, orderID uuid.UUID) (*Order, error) {
	if businessID == uuid.Nil || orderID == uuid.Nil {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and order_id are required"))
	}
	order, err := s.repo.GetOrderByID(ctx, businessID, orderID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NotFound(fmt.Errorf("order not found"))
		}
		return nil, err
	}
	return order, nil
}

// SyncDeliveryFee applies an accepted delivery quote to a pending order so the
// customer pays subtotal plus the quoted fee, never a stale fee.
func (s *Service) SyncDeliveryFee(ctx context.Context, businessID, orderID uuid.UUID, fee int64) (*Order, error) {
	fee = max(fee, 0)
	return s.UpdateOrder(ctx, businessID, orderID, UpdateOrderDTO{DeliveryFee: &fee})
}

func (s *Service) UpdateOrder(ctx context.Context, businessID, orderID uuid.UUID, dto UpdateOrderDTO) (*Order, error) {
	// Lock the order row for the whole read-modify-write so a fee sync, status
	// change or item edit cannot overwrite a concurrent update.
	var order *Order
	err := dbtx.Transaction(ctx, s.repo.db, func(txCtx context.Context) error {
		loaded, err := s.repo.GetOrderByIDForUpdate(txCtx, businessID, orderID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NotFound(fmt.Errorf("order not found"))
			}
			return err
		}
		recalculate := false
		if dto.CustomerID != nil {
			loaded.CustomerID = dto.CustomerID
		}
		now := time.Now().UTC()
		if dto.OrderStatus != nil {
			loaded.OrderStatus = *dto.OrderStatus
			if *dto.OrderStatus == OrderStatusCancelled && loaded.CancelledAt == nil {
				loaded.CancelledAt = &now
			}
			if *dto.OrderStatus == OrderStatusCompleted && loaded.CompletedAt == nil {
				loaded.CompletedAt = &now
			}
		}
		if dto.PaymentStatus != nil {
			loaded.PaymentStatus = *dto.PaymentStatus
			if *dto.PaymentStatus == PaymentStatusPaid && loaded.PaidAt == nil {
				loaded.PaidAt = &now
			}
			if *dto.PaymentStatus == PaymentStatusRefunded {
				if loaded.RefundedAt == nil {
					loaded.RefundedAt = &now
				}
				if loaded.RefundedAmountMinor == 0 {
					loaded.RefundedAmountMinor = loaded.Total
				}
			}
		}
		if dto.FulfillmentStatus != nil {
			loaded.FulfillmentStatus = *dto.FulfillmentStatus
			if *dto.FulfillmentStatus == FulfillmentStatusFulfilled && loaded.FulfilledAt == nil {
				loaded.FulfilledAt = &now
			}
		}
		if dto.DeliveryFee != nil {
			loaded.DeliveryFee = *dto.DeliveryFee
			recalculate = true
		}
		if dto.Discount != nil {
			loaded.Discount = *dto.Discount
			recalculate = true
		}
		if dto.Tax != nil {
			loaded.Tax = *dto.Tax
			recalculate = true
		}

		if recalculate {
			total := loaded.Subtotal - loaded.Discount + loaded.DeliveryFee + loaded.Tax
			if total < 0 {
				total = 0
			}
			loaded.Total = total
		}
		if dto.OrderStatus != nil && *dto.OrderStatus == OrderStatusCancelled {
			if err := s.cancelDelivery(txCtx, businessID, orderID); err != nil {
				return err
			}
		}
		if err := s.repo.UpdateOrder(txCtx, loaded); err != nil {
			return err
		}
		if err := s.emitStatusEvents(txCtx, businessID, loaded); err != nil {
			return err
		}
		order = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	if dto.DeliveryFee != nil && s.deliveryFeeUpdater != nil {
		if err := s.deliveryFeeUpdater.UpdateFeeForOrder(ctx, businessID, orderID, order.DeliveryFee); err != nil {
			return nil, fmt.Errorf("update delivery fee: %w", err)
		}
	}
	return order, nil
}

func (s *Service) emitStatusEvents(ctx context.Context, businessID uuid.UUID, order *Order) error {
	if order.OrderStatus == OrderStatusCancelled || order.PaymentStatus == PaymentStatusRefunded {
		s.restoreStock(ctx, businessID, order)
	}
	if order.PaymentStatus == PaymentStatusPaid {
		// One payment fact, one event. The workflow engine also accepts the
		// legacy payment.successful alias, but emitting both produced two runs.
		if err := s.emit(ctx, businessID, "order.paid", order); err != nil {
			return err
		}
	}
	if order.PaymentStatus == PaymentStatusFailed {
		if err := s.emit(ctx, businessID, "payment.failed", order); err != nil {
			return err
		}
	}
	if order.PaymentStatus == PaymentStatusRefunded {
		if err := s.emit(ctx, businessID, "order.refunded", order); err != nil {
			return err
		}
	}
	if order.OrderStatus == OrderStatusCancelled {
		if err := s.emit(ctx, businessID, "order.cancelled", order); err != nil {
			return err
		}
	}
	if order.OrderStatus == OrderStatusCompleted {
		if err := s.emit(ctx, businessID, "order.delivered", order); err != nil {
			return err
		}
	}
	if order.FulfillmentStatus == FulfillmentStatusFulfilled {
		if err := s.emit(ctx, businessID, "order.shipped", order); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) CancelOrder(ctx context.Context, businessID, orderID uuid.UUID) (*Order, error) {
	order, err := s.GetOrder(ctx, businessID, orderID)
	if err != nil {
		return nil, err
	}
	if err := s.cancelDelivery(ctx, businessID, orderID); err != nil {
		return nil, err
	}
	if order.OrderStatus == OrderStatusCancelled {
		return order, nil
	}
	now := time.Now().UTC()
	order.OrderStatus = OrderStatusCancelled
	if order.CancelledAt == nil {
		order.CancelledAt = &now
	}
	err = dbtx.Transaction(ctx, s.repo.db, func(txCtx context.Context) error {
		if err := s.repo.UpdateOrder(txCtx, order); err != nil {
			return err
		}
		return s.emitStatusEvents(txCtx, businessID, order)
	})
	if err != nil {
		return nil, err
	}
	return order, nil
}

func (s *Service) cancelDelivery(ctx context.Context, businessID, orderID uuid.UUID) error {
	if s.deliveryCanceller == nil {
		return nil
	}
	if err := s.deliveryCanceller.CancelForOrder(ctx, businessID, orderID); err != nil {
		return fmt.Errorf("cancel delivery: %w", err)
	}
	return nil
}

func (s *Service) ListCustomerOrders(ctx context.Context, businessID, customerID uuid.UUID, limit, offset int) ([]Order, int64, error) {
	if businessID == uuid.Nil || customerID == uuid.Nil {
		return nil, 0, apperrors.Invalid(fmt.Errorf("business_id and customer_id are required"))
	}
	return s.repo.ListOrdersByCustomer(ctx, businessID, customerID, limit, offset)
}

// DeleteOrder refuses to delete paid orders — they are protected.
func (s *Service) DeleteOrder(ctx context.Context, businessID, orderID uuid.UUID) error {
	order, err := s.GetOrder(ctx, businessID, orderID)
	if err != nil {
		return err
	}
	if order.PaymentStatus == PaymentStatusPaid {
		return apperrors.Invalid(fmt.Errorf("paid orders cannot be deleted"))
	}
	if err := s.repo.DeleteOrder(ctx, businessID, orderID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NotFound(fmt.Errorf("order not found"))
		}
		return err
	}
	return nil
}

// VerifyOrderPayment marks the order as paid and moves it to processing.
func (s *Service) VerifyOrderPayment(ctx context.Context, businessID, orderID uuid.UUID, reference string) (*Order, error) {
	order, err := s.GetOrder(ctx, businessID, orderID)
	if err != nil {
		return nil, err
	}
	if order.PaymentStatus == PaymentStatusPaid {
		return order, nil
	}
	now := time.Now().UTC()
	order.PaymentStatus = PaymentStatusPaid
	order.PaidAt = &now
	if order.OrderStatus == OrderStatusPending {
		order.OrderStatus = OrderStatusProcessing
	}
	err = dbtx.Transaction(ctx, s.repo.db, func(txCtx context.Context) error {
		claimed, err := s.repo.ClaimOrderPaid(txCtx, order.ID, businessID, now)
		if err != nil {
			return err
		}
		if !claimed {
			return nil
		}
		return s.emitStatusEvents(txCtx, businessID, order)
	})
	if err != nil {
		return nil, err
	}
	return s.GetOrder(ctx, businessID, orderID)
}

// MarkPaidByReference marks the order as paid using its order number or external reference.
func (s *Service) MarkPaidByReference(ctx context.Context, businessID uuid.UUID, reference string) (*Order, error) {
	order, err := s.repo.GetOrderByReferenceOrNumber(ctx, businessID, strings.TrimSpace(reference))
	if err != nil {
		return nil, err
	}
	if order.PaymentStatus == PaymentStatusPaid {
		return order, nil
	}
	return s.MarkPaidByReferenceAmountCurrency(ctx, businessID, reference, order.Total, order.Currency)
}

// MarkPaidByReferenceAmount settles an order only when the paid amount matches
// the order total. A duplicate event returns the paid order without emitting a
// second event.
func (s *Service) MarkPaidByReferenceAmount(ctx context.Context, businessID uuid.UUID, reference string, amountMinor int64) (*Order, error) {
	return s.markPaidByReferenceAmountCurrency(ctx, businessID, reference, amountMinor, "", false)
}

// MarkPaidByReferenceAmountCurrency settles an order only after both the
// minor-unit amount and currency match the order.
func (s *Service) MarkPaidByReferenceAmountCurrency(ctx context.Context, businessID uuid.UUID, reference string, amountMinor int64, currency string) (*Order, error) {
	return s.markPaidByReferenceAmountCurrency(ctx, businessID, reference, amountMinor, currency, true)
}

func (s *Service) markPaidByReferenceAmountCurrency(ctx context.Context, businessID uuid.UUID, reference string, amountMinor int64, currency string, requireCurrency bool) (*Order, error) {
	if businessID == uuid.Nil || strings.TrimSpace(reference) == "" {
		return nil, apperrors.Invalid(fmt.Errorf("business_id and reference are required"))
	}
	order, err := s.repo.GetOrderByReferenceOrNumber(ctx, businessID, strings.TrimSpace(reference))
	if err != nil {
		return nil, err
	}
	if order.PaymentStatus == PaymentStatusPaid {
		return order, nil
	}
	if amountMinor <= 0 {
		return nil, apperrors.Invalid(fmt.Errorf("paid amount must be greater than zero"))
	}
	if amountMinor != order.Total {
		return nil, apperrors.Invalid(fmt.Errorf("paid amount %d does not match order total %d", amountMinor, order.Total))
	}
	expectedCurrency := strings.ToUpper(strings.TrimSpace(order.Currency))
	paymentCurrency := strings.ToUpper(strings.TrimSpace(currency))
	if requireCurrency && paymentCurrency == "" {
		return nil, apperrors.Invalid(fmt.Errorf("paid currency is required"))
	}
	if paymentCurrency != "" && (expectedCurrency == "" || paymentCurrency != expectedCurrency) {
		return nil, apperrors.Invalid(fmt.Errorf("paid currency %s does not match order currency %s", paymentCurrency, expectedCurrency))
	}
	now := time.Now().UTC()
	order.PaymentStatus = PaymentStatusPaid
	order.PaidAt = &now
	if order.OrderStatus == OrderStatusPending {
		order.OrderStatus = OrderStatusProcessing
	}
	err = dbtx.Transaction(ctx, s.repo.db, func(txCtx context.Context) error {
		claimed, err := s.repo.ClaimOrderPaid(txCtx, order.ID, businessID, now)
		if err != nil {
			return err
		}
		if !claimed {
			return nil
		}
		return s.emitStatusEvents(txCtx, businessID, order)
	})
	if err != nil {
		return nil, err
	}
	return order, nil
}

// syncPendingOrderStock is retained as a focused testable helper. Production
// pending-order updates call ReplaceOrderStock inside their transaction instead
// of invoking this outside-the-transaction helper.
func (s *Service) syncPendingOrderStock(ctx context.Context, businessID uuid.UUID, order *Order, previous []OrderItem) {
	if s.stock == nil || order == nil || !order.StockDeducted {
		return
	}
	previousLines := stockLines(previous)
	nextLines := stockLines(order.Items)
	if len(previousLines) == 0 && len(nextLines) == 0 {
		return
	}
	if err := s.stock.ReplaceOrderStock(ctx, businessID, order.ID, previousLines, nextLines); err != nil {
		s.logStockError("pending order stock could not be adjusted", businessID, order.ID, err)
	}
}

func generateOrderNumber() string {
	now := time.Now()
	return fmt.Sprintf("ORD-%s-%04d", now.Format("20060102"), rand.Intn(10000))
}

// SetDeliveryState moves the order along the delivery flow. Only named states
// are accepted so a bad caller cannot invent one.
func (s *Service) SetDeliveryState(ctx context.Context, businessID, orderID uuid.UUID, state string) error {
	switch state {
	case "", "cart", "fulfillment_chosen", "address_set", "quoted", "quote_accepted",
		"awaiting_payment", "paid", "dispatching", "in_transit", "delivered",
		"dispatch_failed", "payment_failed", "expired":
	default:
		return apperrors.Invalid(fmt.Errorf("unknown delivery state %q", state))
	}
	return s.repo.UpdateDeliveryState(ctx, businessID, orderID, state)
}
