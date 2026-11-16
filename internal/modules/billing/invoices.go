package billing

import (
	"context"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kuipid01/bizup/internal/modules/wallets"
	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

// GenerateInvoice creates a postpaid invoice for a completed period. Usage is
// linked through invoice_items, so running it again cannot bill the same event
// twice.
func (s *Service) GenerateInvoice(ctx context.Context, businessID uuid.UUID, periodStart, periodEnd time.Time) (*Invoice, error) {
	return s.generateInvoice(ctx, nil, businessID, periodStart, periodEnd)
}

// GenerateInvoiceAs records the platform admin who generated the invoice.
func (s *Service) GenerateInvoiceAs(ctx context.Context, actorID uuid.UUID, businessID uuid.UUID, periodStart, periodEnd time.Time) (*Invoice, error) {
	return s.generateInvoice(ctx, &actorID, businessID, periodStart, periodEnd)
}

func (s *Service) generateInvoice(ctx context.Context, actorID *uuid.UUID, businessID uuid.UUID, periodStart, periodEnd time.Time) (*Invoice, error) {
	if !periodEnd.After(periodStart) {
		return nil, apperrors.Invalid(fmt.Errorf("period end must be after period start"))
	}
	var existing Invoice
	err := s.repo.DB().WithContext(ctx).Where("business_id = ? AND period_start = ? AND period_end = ? AND status != ?",
		businessID, periodStart, periodEnd, InvoiceVoid).First(&existing).Error
	if err == nil {
		return s.repo.InvoiceByID(ctx, businessID, existing.ID)
	}
	if err != gorm.ErrRecordNotFound {
		return nil, err
	}

	var events []UsageEvent
	if err := s.repo.DB().WithContext(ctx).
		Where("business_id = ? AND settlement_method = ? AND status = ? AND occurred_at >= ? AND occurred_at < ?",
			businessID, SettlementPostpaid, UsageSettled, periodStart, periodEnd).
		Where("NOT EXISTS (SELECT 1 FROM invoice_items ii WHERE ii.related_usage_event_id = usage_events.id)").
		Order("occurred_at ASC").Find(&events).Error; err != nil {
		return nil, err
	}
	var subscriptionAmount int64
	var subscriptionID *uuid.UUID
	currency := s.repo.BusinessCurrency(ctx, businessID)
	if sub, err := s.repo.CurrentSubscription(ctx, businessID); err == nil && sub != nil {
		subscriptionAmount = sub.PriceMinor
		if sub.Currency != "" {
			currency = sub.Currency
		}
		id := sub.ID
		subscriptionID = &id
	}
	if len(events) == 0 && subscriptionAmount == 0 {
		return nil, apperrors.Conflict(fmt.Errorf("there is no billable usage or subscription charge for this period"))
	}

	now := time.Now().UTC()
	terms := 14
	if account, err := s.repo.GetCreditAccount(ctx, businessID); err == nil && account.PaymentTermsDays > 0 {
		terms = account.PaymentTermsDays
	}
	due := periodEnd.AddDate(0, 0, terms)
	invoice := &Invoice{
		ID: uuid.New(), BusinessID: businessID, Currency: currency,
		InvoiceNumber:           fmt.Sprintf("INV-%s-%s", periodStart.Format("200601"), strings.ToUpper(strings.ReplaceAll(uuid.NewString()[:8], "-", ""))),
		SubscriptionAmountMinor: subscriptionAmount, Status: InvoiceIssued,
		PeriodStart: periodStart, PeriodEnd: periodEnd, IssuedAt: &now, DueAt: &due,
	}
	if subscriptionAmount > 0 {
		invoice.Items = append(invoice.Items, InvoiceItem{
			ID: uuid.New(), ItemType: "subscription", Description: "Subscription for the billing period",
			Quantity: 1, UnitPriceMinor: subscriptionAmount, TotalMinor: subscriptionAmount, RelatedSubscriptionID: subscriptionID,
		})
	}
	for _, event := range events {
		amount := event.SettlementAmountMinor
		providerCost := event.SettlementProviderCostMinor
		if amount == 0 {
			amount = event.MerchantChargeMinor
		}
		if providerCost == 0 {
			providerCost = event.ProviderCostNGNMinor
		}
		invoice.UsageAmountMinor += amount
		invoice.Items = append(invoice.Items, InvoiceItem{
			ID: uuid.New(), ItemType: "usage", Description: usageDescription(event.ServiceKey, event.Provider, event.Model),
			Quantity: event.Quantity, UnitPriceMinor: amount, TotalMinor: amount,
			ProviderCostMinor: providerCost, RelatedUsageEventID: &event.ID,
		})
	}
	invoice.TotalMinor = invoice.SubscriptionAmountMinor + invoice.UsageAmountMinor + invoice.AdjustmentsMinor
	invoice.OutstandingAmountMinor = invoice.TotalMinor
	if err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Create(invoice).Error
	}); err != nil {
		return nil, err
	}
	if actorID != nil {
		_ = s.repo.CreateAuditLog(ctx, &AuditLog{
			ActorUserID: actorID, BusinessID: &businessID, Action: "invoice.generate",
			EntityType: "billing_invoice", EntityID: invoice.ID.String(),
			After: jsonb(map[string]any{"invoice_number": invoice.InvoiceNumber, "total_minor": invoice.TotalMinor}),
		})
	}
	return s.repo.InvoiceByID(ctx, businessID, invoice.ID)
}

// PayInvoice applies a wallet payment to a postpaid invoice exactly once.
func (s *Service) PayInvoice(ctx context.Context, businessID, invoiceID uuid.UUID, amountMinor int64, idempotencyKey string) (*Invoice, error) {
	if amountMinor <= 0 {
		return nil, apperrors.Invalid(fmt.Errorf("payment amount must be positive"))
	}
	invoice, err := s.repo.InvoiceByID(ctx, businessID, invoiceID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apperrors.NotFound(fmt.Errorf("invoice not found"))
		}
		return nil, err
	}
	if invoice.Status == InvoicePaid {
		return invoice, nil
	}
	if invoice.Status == InvoiceVoid || invoice.Status == InvoiceDraft {
		return nil, apperrors.Conflict(fmt.Errorf("invoice cannot be paid in its current state"))
	}
	if amountMinor > invoice.OutstandingAmountMinor {
		return nil, apperrors.Invalid(fmt.Errorf("payment exceeds the outstanding amount"))
	}
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		key = uuid.NewString()
	}
	if len(key) > 80 {
		return nil, apperrors.Invalid(fmt.Errorf("idempotency_key is too long"))
	}
	reference := fmt.Sprintf("invpay_%s_%s", invoice.ID.String(), key)
	if _, err := s.walletRepo.TransactionByReference(ctx, reference); err == nil {
		return s.repo.InvoiceByID(ctx, businessID, invoiceID)
	}
	if _, _, _, err := s.walletRepo.Debit(ctx, businessID, amountMinor, reference, "invoice_payment",
		"Invoice "+invoice.InvoiceNumber, map[string]any{"invoice_id": invoice.ID.String()}); err != nil {
		if err == wallets.ErrInsufficientBalance {
			wallet, _, _ := s.repo.WalletView(ctx, businessID)
			available := int64(0)
			if wallet != nil {
				available = wallet.BalanceMinor - wallet.ReservedMinor
			}
			return nil, &InsufficientBalanceError{RequiredMinor: amountMinor, AvailableMinor: available}
		}
		return nil, err
	}
	paid := invoice.PaidAmountMinor + amountMinor
	outstanding := invoice.TotalMinor - paid
	if outstanding < 0 {
		outstanding = 0
	}
	status := InvoicePartiallyPaid
	if outstanding == 0 {
		status = InvoicePaid
	}
	now := time.Now().UTC()
	updates := map[string]any{"paid_amount_minor": paid, "outstanding_amount_minor": outstanding, "status": status, "updated_at": now}
	if status == InvoicePaid {
		updates["paid_at"] = now
	}
	if err := s.repo.DB().WithContext(ctx).Model(&Invoice{}).Where("id = ?", invoice.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	if account, err := s.repo.GetCreditAccount(ctx, businessID); err == nil {
		outstandingCredit := account.OutstandingMinor - amountMinor
		if outstandingCredit < 0 {
			outstandingCredit = 0
		}
		available := account.CreditLimitMinor - outstandingCredit
		if available < 0 {
			available = 0
		}
		_ = s.repo.DB().WithContext(ctx).Model(&CreditAccount{}).Where("id = ?", account.ID).
			Updates(map[string]any{"outstanding_minor": outstandingCredit, "available_credit_minor": available, "updated_at": now}).Error
		_ = s.repo.DB().WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&CreditTransaction{
			AccountID: account.ID, BusinessID: businessID, Kind: "payment", AmountMinor: amountMinor,
			Reference: "credit_payment_" + invoice.ID.String() + "_" + key, Description: "Payment for " + invoice.InvoiceNumber,
			InvoiceID: &invoice.ID,
		}).Error
	}
	return s.repo.InvoiceByID(ctx, businessID, invoiceID)
}

// InvoiceDocument renders a printable HTML invoice. The browser can print it
// to PDF; no internal provider costs are included.
func (s *Service) InvoiceDocument(ctx context.Context, businessID, invoiceID uuid.UUID) ([]byte, error) {
	invoice, err := s.repo.InvoiceByID(ctx, businessID, invoiceID)
	if err != nil {
		return nil, err
	}
	var businessName string
	_ = s.repo.DB().WithContext(ctx).Table("businesses").Select("name").Where("id = ?", businessID).Scan(&businessName).Error
	var body strings.Builder
	fmt.Fprintf(&body, "<!doctype html><html><head><meta charset='utf-8'><title>%s</title><style>body{font-family:Inter,Arial,sans-serif;color:#102018;margin:40px}table{width:100%%;border-collapse:collapse;margin-top:24px}th,td{text-align:left;padding:10px;border-bottom:1px solid #e5e7eb;font-size:14px}th{font-size:11px;text-transform:uppercase;letter-spacing:.08em;color:#66756c}.num{text-align:right}.total{font-size:20px;font-weight:700}.muted{color:#66756c;font-size:13px}@media print{body{margin:0}}</style></head><body>", html.EscapeString(invoice.InvoiceNumber))
	fmt.Fprintf(&body, "<h1>Invoice %s</h1><p class='muted'>%s<br>Period %s – %s<br>Due %s</p>", html.EscapeString(invoice.InvoiceNumber), html.EscapeString(businessName), invoice.PeriodStart.Format("2 Jan 2006"), invoice.PeriodEnd.Format("2 Jan 2006"), formatDate(invoice.DueAt))
	body.WriteString("<table><thead><tr><th>Description</th><th class='num'>Qty</th><th class='num'>Unit</th><th class='num'>Total</th></tr></thead><tbody>")
	for _, item := range invoice.Items {
		fmt.Fprintf(&body, "<tr><td>%s</td><td class='num'>%d</td><td class='num'>%s</td><td class='num'>%s</td></tr>",
			html.EscapeString(item.Description), item.Quantity, formatMinor(item.UnitPriceMinor, invoice.Currency), formatMinor(item.TotalMinor, invoice.Currency))
	}
	body.WriteString("</tbody></table>")
	fmt.Fprintf(&body, "<p class='total num'>Total %s</p><p class='num muted'>Paid %s · Outstanding %s</p><p class='muted'>Status: %s</p></body></html>",
		formatMinor(invoice.TotalMinor, invoice.Currency), formatMinor(invoice.PaidAmountMinor, invoice.Currency), formatMinor(invoice.OutstandingAmountMinor, invoice.Currency), invoice.Status)
	return []byte(body.String()), nil
}

func formatDate(value *time.Time) string {
	if value == nil {
		return "—"
	}
	return value.Format("2 Jan 2006")
}

func formatMinor(amount int64, currency string) string {
	sign := ""
	if amount < 0 {
		sign = "-"
		amount = -amount
	}
	exponent := currencyExponent(currency)
	if exponent == 0 {
		return fmt.Sprintf("%s%s %d", sign, currency, amount)
	}
	scale := int64(1)
	for i := 0; i < exponent; i++ {
		scale *= 10
	}
	return fmt.Sprintf("%s%s %d.%0*d", sign, currency, amount/scale, exponent, amount%scale)
}
