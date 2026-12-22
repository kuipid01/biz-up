package conversations

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/orders"
)

// checkoutFlowRepo is a small in-memory repository for checkout race tests.
// WithConversationLock really serializes callers (like the PostgreSQL advisory
// lock) and records how many locks overlap.
type checkoutFlowRepo struct {
	ConversationRepository

	mu   sync.Mutex
	conv *Conversation

	lockMu       sync.Mutex
	lockCalls    atomic.Int32
	activeLocks  atomic.Int32
	maxLocksSeen atomic.Int32
}

func (r *checkoutFlowRepo) GetConversationByID(_ context.Context, businessID, convID uuid.UUID) (*Conversation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conv == nil || r.conv.ID != convID || r.conv.BusinessID != businessID {
		return nil, nil
	}
	return r.conv, nil
}

func (r *checkoutFlowRepo) GetBusiness(_ context.Context, businessID uuid.UUID) (*PublicBusiness, error) {
	return &PublicBusiness{ID: businessID, Name: "Test store", Currency: "NGN"}, nil
}

func (r *checkoutFlowRepo) SaveDraftOrder(_ context.Context, businessID, conversationID uuid.UUID, draftOrder models.JSONB, activeOrderID *uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conv.ID != conversationID || r.conv.BusinessID != businessID {
		return errors.New("conversation not found")
	}
	r.conv.DraftOrder = append(models.JSONB(nil), draftOrder...)
	if activeOrderID != nil {
		id := *activeOrderID
		r.conv.ActiveOrderID = &id
	}
	return nil
}

func (r *checkoutFlowRepo) FindActiveVariantsBySKUs(context.Context, uuid.UUID, []string) ([]ActiveVariantRow, error) {
	return nil, nil
}

func (r *checkoutFlowRepo) WithConversationLock(_ context.Context, _, _ uuid.UUID, fn func() error) error {
	r.lockMu.Lock()
	defer r.lockMu.Unlock()
	r.lockCalls.Add(1)
	active := r.activeLocks.Add(1)
	defer r.activeLocks.Add(-1)
	for {
		seen := r.maxLocksSeen.Load()
		if active <= seen || r.maxLocksSeen.CompareAndSwap(seen, active) {
			break
		}
	}
	return fn()
}

// checkoutFlowOrders stores orders in memory and counts create/update calls.
type checkoutFlowOrders struct {
	mu          sync.Mutex
	orders      map[uuid.UUID]*orders.Order
	seq         int
	createCalls int
	updateCalls int
}

func (o *checkoutFlowOrders) CreateOrder(_ context.Context, businessID uuid.UUID, dto orders.CreateOrderDTO) (*orders.Order, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.createCalls++
	o.seq++
	var subtotal int64
	items := make([]orders.OrderItem, 0, len(dto.Items))
	for _, item := range dto.Items {
		total := int64(item.Quantity) * item.UnitPrice
		subtotal += total
		items = append(items, orders.OrderItem{
			ProductID: item.ProductID, VariantID: item.VariantID, ProductName: item.ProductName,
			SKU: item.SKU, VariantName: item.VariantName, Quantity: item.Quantity,
			UnitPrice: item.UnitPrice, Total: total,
		})
	}
	total := subtotal - dto.Discount + dto.DeliveryFee + dto.Tax
	if total < 0 {
		total = 0
	}
	order := &orders.Order{
		ID: uuid.New(), BusinessID: businessID, CustomerID: dto.CustomerID,
		OrderNumber: "ORD-" + uuid.NewString()[:8], Currency: dto.Currency,
		Subtotal: subtotal, Discount: dto.Discount, DeliveryFee: dto.DeliveryFee, Tax: dto.Tax, Total: total,
		PaymentStatus: orders.PaymentStatusPending, OrderStatus: orders.OrderStatusPending,
		PaymentMethod: dto.PaymentMethod, Source: dto.Source, ConversationID: dto.ConversationID,
		Items: items,
	}
	o.orders[order.ID] = order
	return order, nil
}

func (o *checkoutFlowOrders) GetOrder(_ context.Context, businessID, orderID uuid.UUID) (*orders.Order, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	order := o.orders[orderID]
	if order == nil || order.BusinessID != businessID {
		return nil, nil
	}
	return order, nil
}

func (o *checkoutFlowOrders) UpdatePendingOrderItems(_ context.Context, businessID, orderID uuid.UUID, items []orders.CreateOrderItemDTO, discount, deliveryFee, tax int64, paymentMethod string) (*orders.Order, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.updateCalls++
	order := o.orders[orderID]
	if order == nil || order.BusinessID != businessID {
		return nil, errors.New("order not found")
	}
	var subtotal int64
	built := make([]orders.OrderItem, 0, len(items))
	for _, item := range items {
		total := int64(item.Quantity) * item.UnitPrice
		subtotal += total
		built = append(built, orders.OrderItem{
			ProductID: item.ProductID, VariantID: item.VariantID, ProductName: item.ProductName,
			SKU: item.SKU, VariantName: item.VariantName, Quantity: item.Quantity,
			UnitPrice: item.UnitPrice, Total: total,
		})
	}
	order.Items = built
	order.Subtotal = subtotal
	order.Discount = discount
	order.DeliveryFee = deliveryFee
	order.Tax = tax
	total := subtotal - discount + deliveryFee + tax
	if total < 0 {
		total = 0
	}
	order.Total = total
	if paymentMethod != "" {
		order.PaymentMethod = paymentMethod
	}
	return order, nil
}

func (o *checkoutFlowOrders) SetDeliveryState(context.Context, uuid.UUID, uuid.UUID, string) error {
	return nil
}

func (o *checkoutFlowOrders) SyncDeliveryFee(_ context.Context, _, _ uuid.UUID, fee int64) (*orders.Order, error) {
	return nil, nil
}

// checkoutFlowPayments simulates the card provider. It can fail, sleep and
// count how many links it created.
type checkoutFlowPayments struct {
	mu        sync.Mutex
	fail      bool
	delay     time.Duration
	linkCalls int
}

func (p *checkoutFlowPayments) GetPaymentOptions(context.Context, uuid.UUID) (*assistant.PaymentOptions, error) {
	return &assistant.PaymentOptions{Card: true}, nil
}

func (p *checkoutFlowPayments) CreateStorePaymentLink(_ context.Context, _ uuid.UUID, req assistant.PaymentLinkRequest) (string, error) {
	p.mu.Lock()
	p.linkCalls++
	fail := p.fail
	delay := p.delay
	p.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if fail {
		return "", errors.New("payment provider unavailable")
	}
	return "https://pay.example/order/" + req.Reference, nil
}

func (p *checkoutFlowPayments) ValidateCOD(context.Context, uuid.UUID, uuid.UUID, int64, string) (*assistant.CODEligibility, error) {
	return &assistant.CODEligibility{Allowed: true}, nil
}

// checkoutFlowHub allows pickup only, so checkout never needs a delivery pin.
type checkoutFlowHub struct{}

func (h *checkoutFlowHub) CheckoutQuote(context.Context, uuid.UUID, deliveryhub.Point, int64) (*deliveryhub.CheckoutQuote, error) {
	return &deliveryhub.CheckoutQuote{OK: true}, nil
}

func (h *checkoutFlowHub) OfferCheckoutQuote(context.Context, uuid.UUID, deliveryhub.Point, int64) (*deliveryhub.CheckoutQuote, error) {
	return &deliveryhub.CheckoutQuote{OK: true}, nil
}

func (h *checkoutFlowHub) Options(context.Context, uuid.UUID) (*deliveryhub.CheckoutOptions, error) {
	return &deliveryhub.CheckoutOptions{PickupAllowed: true, DeliveryAllowed: false}, nil
}

func (h *checkoutFlowHub) AcceptCheckoutQuote(context.Context, uuid.UUID, uuid.UUID, *uuid.UUID, deliveryhub.Point, int64, string) (*deliveryhub.QuoteRecord, error) {
	return nil, nil
}

func (h *checkoutFlowHub) SetOrderDeliveryState(context.Context, uuid.UUID, uuid.UUID, string) error {
	return nil
}

func (h *checkoutFlowHub) BookProviderOrder(context.Context, uuid.UUID, uuid.UUID) (string, error) {
	return "", nil
}

func newCheckoutFlowService(t *testing.T) (*Service, *checkoutFlowRepo, *checkoutFlowOrders, *checkoutFlowPayments, *Conversation) {
	t.Helper()
	businessID, customerID := uuid.New(), uuid.New()
	email := "ada@example.com"
	phone := "+2348011223344"
	draft := assistant.DraftOrder{
		Currency:        "NGN",
		FulfillmentMode: "pickup",
		Items: []assistant.DraftItem{{
			ProductID: uuid.New(), VariantID: uuid.New(), SKU: "SKU-1",
			Title: "Shirt", Quantity: 1, UnitPriceMinor: 500000,
		}},
	}
	draft.Recalculate("NGN")
	conv := &Conversation{
		ID: uuid.New(), BusinessID: businessID, CustomerID: &customerID,
		Channel: "web", Status: ConversationStatusYou,
		DraftOrder: encodeDraftOrder(draft),
		Customer: &customers.Customer{
			ID: customerID, BusinessID: businessID,
			FirstName: "Ada", LastName: "Obi", Email: &email, Phone: &phone,
		},
	}
	repo := &checkoutFlowRepo{conv: conv}
	orderGateway := &checkoutFlowOrders{orders: make(map[uuid.UUID]*orders.Order)}
	payments := &checkoutFlowPayments{}
	svc := NewService(repo, nil, nil)
	svc.orderGateway = orderGateway
	svc.paymentGateway = payments
	svc.deliveryHubQuote = &checkoutFlowHub{}
	return svc, repo, orderGateway, payments, conv
}

// TestWebCheckoutSerializesConcurrentRequests simulates a double click on the
// secure checkout page. Both requests must run one after the other, create one
// order, and reuse the one payment link.
func TestWebCheckoutSerializesConcurrentRequests(t *testing.T) {
	svc, repo, orderGateway, payments, conv := newCheckoutFlowService(t)
	payments.delay = 40 * time.Millisecond

	start := make(chan struct{})
	results := make([]string, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], _, errs[i] = svc.RunWebCheckout(context.Background(), conv, "card", "pickup", "")
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("checkout %d failed: %v", i, err)
		}
	}
	if got := repo.maxLocksSeen.Load(); got != 1 {
		t.Fatalf("max concurrent conversation locks = %d, want 1", got)
	}
	if got := repo.lockCalls.Load(); got != 2 {
		t.Fatalf("conversation lock calls = %d, want 2", got)
	}
	if orderGateway.createCalls != 1 {
		t.Fatalf("CreateOrder calls = %d, want 1 (duplicate order)", orderGateway.createCalls)
	}
	if orderGateway.updateCalls != 1 {
		t.Fatalf("UpdatePendingOrderItems calls = %d, want 1 (pending order reuse)", orderGateway.updateCalls)
	}
	if payments.linkCalls != 1 {
		t.Fatalf("CreateStorePaymentLink calls = %d, want 1 (duplicate link)", payments.linkCalls)
	}
	if results[0] == "" || results[0] != results[1] {
		t.Fatalf("checkout messages differ: %q vs %q", results[0], results[1])
	}
	if !strings.Contains(results[0], "https://pay.example/order/") {
		t.Fatalf("checkout message missing payment link: %q", results[0])
	}
}

// TestCardCheckoutLinksOrderBeforeProviderFailureAndRetry simulates a provider
// failure after the order exists. The retry must reuse the same pending order
// (no duplicate) and the next checkout must reuse the stored payment link.
func TestCardCheckoutLinksOrderBeforeProviderFailureAndRetry(t *testing.T) {
	svc, repo, orderGateway, payments, conv := newCheckoutFlowService(t)
	payments.fail = true
	req := assistant.CheckoutRequest{
		BusinessID: conv.BusinessID, ConversationID: conv.ID,
		Method: "card", FulfillmentMode: "pickup",
	}

	first, err := svc.checkout(context.Background(), req)
	if err != nil {
		t.Fatalf("first checkout returned error: %v", err)
	}
	if first == nil || !first.Handover {
		t.Fatalf("first checkout should hand over after provider failure, got %+v", first)
	}
	if orderGateway.createCalls != 1 {
		t.Fatalf("CreateOrder calls = %d, want 1", orderGateway.createCalls)
	}
	if repo.conv.ActiveOrderID == nil {
		t.Fatal("pending order was not linked to the conversation before the provider call")
	}
	linkedOrderID := *repo.conv.ActiveOrderID
	draftAfterFailure := decodeDraftOrder(repo.conv.DraftOrder)
	if draftAfterFailure.OrderNumber == "" {
		t.Fatal("draft has no order number after provider failure")
	}
	if draftAfterFailure.PaymentLink != "" {
		t.Fatalf("draft stored a payment link after provider failure: %q", draftAfterFailure.PaymentLink)
	}

	// Retry with the provider healthy: same order, one link, no duplicate.
	payments.mu.Lock()
	payments.fail = false
	payments.mu.Unlock()
	second, err := svc.checkout(context.Background(), req)
	if err != nil {
		t.Fatalf("retry checkout returned error: %v", err)
	}
	if second == nil || second.Handover {
		t.Fatalf("retry checkout should succeed, got %+v", second)
	}
	if orderGateway.createCalls != 1 {
		t.Fatalf("CreateOrder calls after retry = %d, want 1 (duplicate order)", orderGateway.createCalls)
	}
	if orderGateway.updateCalls != 1 {
		t.Fatalf("UpdatePendingOrderItems calls after retry = %d, want 1 (order not reused)", orderGateway.updateCalls)
	}
	if repo.conv.ActiveOrderID == nil || *repo.conv.ActiveOrderID != linkedOrderID {
		t.Fatalf("active order changed after retry: got %v, want %s", repo.conv.ActiveOrderID, linkedOrderID)
	}
	if payments.linkCalls != 2 {
		t.Fatalf("CreateStorePaymentLink calls = %d, want 2 (one failed, one success)", payments.linkCalls)
	}
	if !strings.Contains(second.Message, "https://pay.example/order/") {
		t.Fatalf("retry message missing payment link: %q", second.Message)
	}
	draft := decodeDraftOrder(repo.conv.DraftOrder)
	if draft.PaymentLink == "" {
		t.Fatal("draft did not store the created payment link")
	}
	storedLink := draft.PaymentLink

	// A later checkout of the same pending order reuses the stored link.
	third, err := svc.checkout(context.Background(), req)
	if err != nil {
		t.Fatalf("third checkout returned error: %v", err)
	}
	if third == nil || third.Handover {
		t.Fatalf("third checkout should succeed, got %+v", third)
	}
	if payments.linkCalls != 2 {
		t.Fatalf("CreateStorePaymentLink calls = %d, want 2 (stored link was not reused)", payments.linkCalls)
	}
	if orderGateway.createCalls != 1 {
		t.Fatalf("CreateOrder calls after repeat checkout = %d, want 1", orderGateway.createCalls)
	}
	if !strings.Contains(third.Message, storedLink) {
		t.Fatalf("repeat checkout message %q does not contain stored link %q", third.Message, storedLink)
	}
}
