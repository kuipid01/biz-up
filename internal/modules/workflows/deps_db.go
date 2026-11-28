package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/modules/billing"
	"github.com/kuipid01/bizup/internal/modules/wallets"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// Notifier abstracts the channel integration so the engine does not depend on
// a specific provider. A nil notifier records the request as unconfigured.
type Notifier interface {
	Send(ctx context.Context, businessID uuid.UUID, channel, recipient, text string) (string, error)
}

// DBDeps is the production implementation of Deps.
type DBDeps struct {
	db               *gorm.DB
	notifier         Notifier
	wallets          *wallets.Service
	billing          *billing.Service
	deliveryAssigner DeliveryAssigner
}

// DeliveryAssigner is implemented by the deliveries service. The workflow
// engine persists the delivery through this small interface so it does not
// depend on the deliveries package's internal repository.
type DeliveryAssigner interface {
	AssignForOrder(ctx context.Context, businessID, orderID, riderID uuid.UUID, feeMinor int64, note string) (map[string]any, error)
	CancelForOrder(ctx context.Context, businessID, orderID uuid.UUID) error
}

func NewDBDeps(db *gorm.DB, notifier Notifier, walletServices ...*wallets.Service) *DBDeps {
	deps := &DBDeps{db: db, notifier: notifier}
	if len(walletServices) > 0 {
		deps.wallets = walletServices[0]
	}
	return deps
}

func (d *DBDeps) SetBilling(service *billing.Service) { d.billing = service }

func (d *DBDeps) SetDeliveryAssigner(assigner DeliveryAssigner) { d.deliveryAssigner = assigner }

func (d *DBDeps) AssignDelivery(ctx context.Context, businessID, orderID, riderID uuid.UUID, feeMinor int64) (map[string]any, error) {
	if d.deliveryAssigner == nil {
		return nil, fmt.Errorf("delivery persistence is not configured")
	}
	return d.deliveryAssigner.AssignForOrder(ctx, businessID, orderID, riderID, feeMinor, "Assigned by workflow automation.")
}

func (d *DBDeps) FindRider(ctx context.Context, businessID uuid.UUID, zone string) (*Rider, error) {
	var riders []Rider
	if err := d.db.WithContext(ctx).
		Where("business_id = ? AND is_active = true AND is_available = true", businessID).
		Order("fee_minor ASC, created_at ASC").
		Find(&riders).Error; err != nil {
		return nil, fmt.Errorf("look up riders: %w", err)
	}
	for i := range riders {
		decodeRider(&riders[i])
		if zone == "" {
			return &riders[i], nil
		}
		for _, name := range riders[i].ZoneNameList {
			if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(zone)) {
				return &riders[i], nil
			}
		}
		for _, id := range riders[i].ZoneIDList {
			if strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(zone)) {
				return &riders[i], nil
			}
		}
	}
	return nil, fmt.Errorf("no available rider serves zone %q", zone)
}

func (d *DBDeps) RequestQuote(ctx context.Context, businessID uuid.UUID, zone string, totalMinor int64) ([]Quote, error) {
	providers, err := d.connectedProviders(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if len(providers) == 0 {
		return nil, apperrors.Invalid(fmt.Errorf("no delivery provider is connected"))
	}

	var quotes []Quote
	failures := make([]string, 0, len(providers))
	failureErrors := make([]error, 0, len(providers))
	for _, p := range providers {
		adapter, err := newDeliveryAdapter(p.Slug, providerConfigMap(p), d.db)
		if err != nil {
			failures = append(failures, providerFailureReason(p.Slug, err))
			failureErrors = append(failureErrors, err)
			continue
		}
		found, err := adapter.Quote(ctx, businessID, DeliveryQuoteRequest{Zone: zone, OrderTotalMinor: totalMinor})
		if err != nil {
			failures = append(failures, providerFailureReason(p.Slug, err))
			failureErrors = append(failureErrors, err)
			continue
		}
		quotes = append(quotes, found...)
	}
	if len(quotes) == 0 {
		message := fmt.Sprintf("no delivery quote could be obtained (%s)", strings.Join(failures, "; "))
		// Keep a provider rejection (bad address, no courier on this route) as
		// a 4xx instead of flattening it into an opaque 503. Only a genuine
		// provider/config failure should look like an outage.
		if len(failureErrors) > 0 && allCallerFixable(failureErrors) {
			return nil, apperrors.Invalid(fmt.Errorf("%s", message))
		}
		return nil, fmt.Errorf("%s", message)
	}
	sort.SliceStable(quotes, func(i, j int) bool { return quotes[i].PriceMinor < quotes[j].PriceMinor })
	return quotes, nil
}

func providerFailureReason(slug string, err error) string {
	message := err.Error()
	if strings.HasPrefix(message, slug+":") {
		return message
	}
	return fmt.Sprintf("%s: %s", slug, message)
}

func allCallerFixable(failures []error) bool {
	if len(failures) == 0 {
		return false
	}
	for _, failure := range failures {
		status, ok := apperrors.HTTPStatus(failure)
		if !ok || status < http.StatusBadRequest || status >= http.StatusInternalServerError {
			return false
		}
	}
	return true
}

func (d *DBDeps) BookDelivery(ctx context.Context, businessID uuid.UUID, orderID, quoteID string) (map[string]any, error) {
	if strings.TrimSpace(quoteID) == "" {
		return nil, fmt.Errorf("no delivery quote has been selected")
	}
	quote, err := decodeQuote(quoteID)
	if err != nil {
		return nil, err
	}
	if quote.BusinessID != businessID.String() {
		return nil, fmt.Errorf("the selected delivery quote does not belong to this business")
	}

	var provider Provider
	if err := d.db.WithContext(ctx).
		Where("business_id = ? AND slug = ? AND is_connected = true", businessID, quote.Provider).
		First(&provider).Error; err != nil {
		return nil, fmt.Errorf("the delivery provider for this quote is not connected")
	}
	adapter, err := newDeliveryAdapter(provider.Slug, providerConfigMap(provider), d.db)
	if err != nil {
		return nil, err
	}

	if d.wallets != nil && quote.PriceMinor > 0 {
		balance, _, err := d.wallets.Balance(ctx, businessID)
		if err != nil {
			return nil, fmt.Errorf("load delivery wallet: %w", err)
		}
		// The carrier cost is the provider cost and Biztika adds its configured
		// service fee. Use the billing engine's quote when available so the
		// pre-check matches the price that will actually be charged.
		required := quote.PriceMinor + (quote.PriceMinor*5+99)/100
		if d.billing != nil {
			priced, err := d.billing.QuoteShippingBooking(ctx, businessID, quote.Provider, quoteID, quote.PriceMinor, time.Now().UTC())
			if err != nil {
				return nil, fmt.Errorf("price delivery booking: %w", err)
			}
			required = priced.MerchantChargeMinor
		}
		if balance < required {
			return nil, apperrors.Conflict(fmt.Errorf("insufficient wallet balance: the quote and service fee require %d minor units but the wallet has %d; fund the wallet first", required, balance))
		}
	}

	booking, err := adapter.Book(ctx, businessID, quote)
	if err != nil {
		return nil, err
	}
	booking["quote_id"] = quoteID

	charge := quote.PriceMinor
	if fee, ok := booking["shipping_fee_minor"].(int64); ok && fee > 0 {
		charge = fee
	}
	if charge > 0 {
		bookingRef := fmt.Sprint(booking["provider_order_id"])
		switch {
		case d.billing != nil:
			if err := d.billing.RecordShippingBooking(ctx, businessID, quote.Provider, bookingRef, charge, time.Now().UTC()); err != nil {
				return nil, fmt.Errorf("delivery was booked as %s but the usage charge failed: %w", bookingRef, err)
			}
		case d.wallets != nil:
			reference := fmt.Sprintf("delivery:%s:%v", quote.Provider, booking["provider_order_id"])
			if _, err := d.wallets.ChargeDelivery(ctx, businessID, charge, reference, "Delivery booking via "+quote.Provider); err != nil {
				return nil, fmt.Errorf("delivery was booked as %v but the wallet charge failed: %w", booking["provider_order_id"], err)
			}
		}
		booking["wallet_charge_minor"] = charge
	}

	// Persist the booking so carrier status webhooks have a row to update. A
	// failure here is reported rather than silently losing a paid for parcel.
	if err := d.recordShipment(ctx, businessID, orderID, quote, booking, charge); err != nil {
		return nil, fmt.Errorf("delivery was booked as %v but the shipment record failed: %w", booking["provider_order_id"], err)
	}
	return booking, nil
}

func (d *DBDeps) Notify(ctx context.Context, businessID uuid.UUID, channel, recipient, text string, meta NotificationMeta) (string, error) {
	if d.notifier == nil {
		return "unconfigured-" + channel, nil
	}
	key := strings.TrimSpace(meta.IdempotencyKey)
	if key == "" || meta.ExecutionID == uuid.Nil {
		return d.notifier.Send(ctx, businessID, channel, recipient, text)
	}

	delivery := NotificationDelivery{
		BusinessID: businessID, ExecutionID: meta.ExecutionID, NodeID: meta.NodeID,
		Channel: channel, Recipient: recipient, IdempotencyKey: key,
		Status: NotificationDeliveryPending,
	}
	claim := d.db.WithContext(ctx).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "idempotency_key"}}, DoNothing: true}).
		Create(&delivery)
	if claim.Error != nil {
		return "", fmt.Errorf("claim notification delivery: %w", claim.Error)
	}
	if claim.RowsAffected == 0 {
		var existing NotificationDelivery
		if err := d.db.WithContext(ctx).Where("idempotency_key = ?", key).First(&existing).Error; err != nil {
			return "", fmt.Errorf("load notification delivery: %w", err)
		}
		switch existing.Status {
		case NotificationDeliverySent:
			return existing.ProviderMessageID, nil
		case NotificationDeliveryPending:
			return "", fmt.Errorf("a previous %s delivery to %s has an unknown outcome; not resending automatically", channel, recipient)
		case NotificationDeliveryFailed:
			retry := d.db.WithContext(ctx).Model(&NotificationDelivery{}).
				Where("id = ? AND status = ?", existing.ID, NotificationDeliveryFailed).
				Updates(map[string]any{"status": NotificationDeliveryPending, "error": "", "provider_message_id": ""})
			if retry.Error != nil {
				return "", fmt.Errorf("retry notification delivery: %w", retry.Error)
			}
			if retry.RowsAffected == 0 {
				return "", fmt.Errorf("a previous %s delivery to %s is already being retried", channel, recipient)
			}
		default:
			return "", fmt.Errorf("notification delivery %s has unexpected status %q", key, existing.Status)
		}
	}

	messageID, err := d.notifier.Send(ctx, businessID, channel, recipient, text)
	if err != nil {
		_ = d.db.WithContext(ctx).Model(&NotificationDelivery{}).Where("idempotency_key = ?", key).
			Updates(map[string]any{"status": NotificationDeliveryFailed, "error": err.Error()}).Error
		return "", err
	}
	if err := d.db.WithContext(ctx).Model(&NotificationDelivery{}).Where("idempotency_key = ?", key).
		Updates(map[string]any{
			"status": NotificationDeliverySent, "provider_message_id": messageID, "error": "",
		}).Error; err != nil {
		return "", fmt.Errorf("record notification delivery: %w", err)
	}
	return messageID, nil
}

func (d *DBDeps) UpdateOrderStatus(ctx context.Context, businessID uuid.UUID, orderID, status string) error {
	if orderID == "" {
		return fmt.Errorf("order id is required")
	}
	id, err := uuid.Parse(orderID)
	if err != nil {
		return fmt.Errorf("invalid order id: %w", err)
	}
	if status == "cancelled" {
		if d.deliveryAssigner == nil {
			return fmt.Errorf("delivery cancellation is not configured")
		}
		if err := d.deliveryAssigner.CancelForOrder(ctx, businessID, id); err != nil {
			return fmt.Errorf("cancel delivery for order: %w", err)
		}
	}
	res := d.db.WithContext(ctx).Table("orders").
		Where("id = ? AND business_id = ?", id, businessID).
		Update("order_status", status)
	if res.Error != nil {
		return fmt.Errorf("update order status: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("order not found for this business")
	}
	return nil
}

func (d *DBDeps) AddCustomerTag(ctx context.Context, businessID uuid.UUID, customerID, tag string, remove bool) error {
	if customerID == "" {
		return fmt.Errorf("customer id is required")
	}
	id, err := uuid.Parse(customerID)
	if err != nil {
		return fmt.Errorf("invalid customer id: %w", err)
	}
	var raw []byte
	if err := d.db.WithContext(ctx).Table("customers").
		Select("tags").Where("id = ? AND business_id = ?", id, businessID).
		Scan(&raw).Error; err != nil {
		return fmt.Errorf("load customer tags: %w", err)
	}
	var tags []string
	_ = json.Unmarshal(raw, &tags)
	if remove {
		kept := tags[:0]
		for _, t := range tags {
			if !strings.EqualFold(t, tag) {
				kept = append(kept, t)
			}
		}
		tags = kept
	} else {
		found := false
		for _, t := range tags {
			if strings.EqualFold(t, tag) {
				found = true
				break
			}
		}
		if !found {
			tags = append(tags, tag)
		}
	}
	encoded, _ := json.Marshal(tags)
	return d.db.WithContext(ctx).Table("customers").
		Where("id = ? AND business_id = ?", id, businessID).
		Update("tags", encoded).Error
}

func (d *DBDeps) ApplyDiscount(ctx context.Context, businessID uuid.UUID, orderID string, percent float64) error {
	if orderID == "" {
		return fmt.Errorf("order id is required")
	}
	id, err := uuid.Parse(orderID)
	if err != nil {
		return fmt.Errorf("invalid order id: %w", err)
	}
	var row struct {
		Subtotal int64
		Delivery int64
		Tax      int64
	}
	if err := d.db.WithContext(ctx).Table("orders").
		Select("subtotal, delivery_fee AS delivery, tax").
		Where("id = ? AND business_id = ?", id, businessID).
		Scan(&row).Error; err != nil {
		return fmt.Errorf("load order totals: %w", err)
	}
	discount := int64(float64(row.Subtotal) * percent / 100.0)
	total := row.Subtotal - discount + row.Delivery + row.Tax
	if total < 0 {
		total = 0
	}
	return d.db.WithContext(ctx).Table("orders").
		Where("id = ? AND business_id = ?", id, businessID).
		Updates(map[string]any{"discount": discount, "total": total}).Error
}

var privateRanges = func() []*net.IPNet {
	cidrs := []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "169.254.0.0/16", "::1/128", "fc00::/7"}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

func (d *DBDeps) CallWebhook(ctx context.Context, businessID uuid.UUID, rawURL string, payload map[string]any) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("webhook URL must be a valid http(s) URL")
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil {
		return fmt.Errorf("resolve webhook host: %w", err)
	}
	for _, ip := range ips {
		for _, block := range privateRanges {
			if block.Contains(ip) {
				return fmt.Errorf("webhook host resolves to a private address")
			}
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode webhook payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Biztika-Business", businessID.String())
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("call webhook: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}
	return nil
}

func (d *DBDeps) connectedProviders(ctx context.Context, businessID uuid.UUID) ([]Provider, error) {
	var providers []Provider
	err := d.db.WithContext(ctx).
		Where("business_id = ? AND is_connected = true", businessID).
		Order("slug ASC").Find(&providers).Error
	if err != nil {
		return nil, fmt.Errorf("load delivery providers: %w", err)
	}
	return providers, nil
}

// providerConfigMap merges the platform-held credentials with whatever the
// business saved. Platform keys come first so a merchant who configured their
// own account keeps using it, and empty saved strings never blank a key out.
func providerConfigMap(provider Provider) map[string]any {
	config := map[string]any{}
	if platform, ok := platformProviderCredentials(provider.Slug); ok {
		for key, value := range platform {
			config[key] = value
		}
	}
	if len(provider.Config) > 0 {
		stored := map[string]any{}
		if err := json.Unmarshal(provider.Config, &stored); err == nil {
			for key, value := range stored {
				if text, isText := value.(string); isText && strings.TrimSpace(text) == "" {
					continue
				}
				config[key] = value
			}
		}
	}
	return config
}
