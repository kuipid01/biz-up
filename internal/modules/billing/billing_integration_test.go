package billing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/wallets"
)

func testBillingDB(t *testing.T) *gorm.DB {
	t.Helper()
	port, _ := strconv.Atoi(envOr("DB_PORT", "5432"))
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		envOr("DB_USER", "postgres"), os.Getenv("DB_PASSWORD"), envOr("DB_HOST", "localhost"), port, envOr("DB_NAME", "bizup"))
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping billing test: %v", err)
	}
	return db
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func newBillingFixture(t *testing.T, balanceMinor int64, rateCards []ProviderRateCard, rules []PricingRule) (*Service, *gorm.DB, uuid.UUID) {
	t.Helper()
	db := testBillingDB(t)
	business := models.Business{Name: "Billing test " + uuid.NewString()[:8], BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	if err := db.Create(&business).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
	owner := models.User{FirstName: "Billing", LastName: "Owner", Email: "billing-" + uuid.NewString() + "@example.test"}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}
	joinedAt := time.Now().UTC()
	if err := db.Create(&models.BusinessMember{
		UserID: owner.ID, BusinessID: business.ID,
		Role: models.BusinessRoleOwner, Status: models.MembershipStatusActive, JoinedAt: &joinedAt,
	}).Error; err != nil {
		t.Fatalf("create owner membership: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM billing_audit_logs WHERE business_id = ?", business.ID)
		db.Exec("DELETE FROM invoice_items WHERE invoice_id IN (SELECT id FROM billing_invoices WHERE business_id = ?)", business.ID)
		for _, table := range []string{"wallet_transactions", "billing_invoices", "usage_events", "wallet_reservations", "credit_transactions", "subscription_checkouts", "business_subscriptions", "credit_accounts", "whatsapp_billing_settings", "channel_connections"} {
			db.Exec("DELETE FROM "+table+" WHERE business_id = ?", business.ID)
		}
		db.Exec("DELETE FROM business_wallets WHERE business_id = ?", business.ID)
		db.Exec("DELETE FROM business_members WHERE user_id = ?", owner.ID)
		db.Exec("DELETE FROM users WHERE id = ?", owner.ID)
		db.Exec("DELETE FROM businesses WHERE id = ?", business.ID)
		for _, card := range rateCards {
			db.Where("provider = ? AND source_reference = ?", card.Provider, card.SourceReference).Delete(&ProviderRateCard{})
		}
		for _, rule := range rules {
			db.Where("service_key = ? AND provider = ?", rule.ServiceKey, rule.Provider).Delete(&PricingRule{})
		}
	})
	if err := db.Create(&wallets.Wallet{BusinessID: business.ID, Currency: "NGN", BalanceMinor: balanceMinor, Version: 1}).Error; err != nil {
		t.Fatalf("create wallet: %v", err)
	}
	for i := range rateCards {
		if err := db.Create(&rateCards[i]).Error; err != nil {
			t.Fatalf("create rate card: %v", err)
		}
	}
	for i := range rules {
		if err := db.Create(&rules[i]).Error; err != nil {
			t.Fatalf("create pricing rule: %v", err)
		}
	}
	service := New(NewRepository(db), wallets.NewRepository(db), Config{Currency: "NGN"})
	return service, db, business.ID
}

func TestPricingUsesProviderCostAndConfiguredMarkup(t *testing.T) {
	provider := "openai-" + uuid.NewString()[:8]
	card := ProviderRateCard{Provider: provider, ServiceKey: DefaultServiceAI, ModelOrCategory: "test-model", Currency: "NGN",
		InputRateNanos: 1_000_000, OutputRateNanos: 2_000_000, EffectiveFrom: time.Now().Add(-time.Hour), Active: true, SourceReference: provider}
	rule := PricingRule{ServiceKey: DefaultServiceAI, Provider: provider, MarkupType: "percentage", MarkupBPS: 4000,
		Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true}
	service, db, businessID := newBillingFixture(t, 100_000, []ProviderRateCard{card}, []PricingRule{rule})

	event, err := service.RecordUsage(context.Background(), UsageInput{
		BusinessID: businessID, ServiceKey: DefaultServiceAI, Provider: provider, Model: "test-model",
		InputTokens: 1000, OutputTokens: 1000, IdempotencyKey: "ai_" + uuid.NewString(), OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("record usage: %v", err)
	}
	if event.ProviderCostNGNMinor != 300 || event.BizUpFeeMinor != 120 || event.MerchantChargeMinor != 420 {
		t.Fatalf("pricing = cost %d fee %d charge %d, want 300/120/420", event.ProviderCostNGNMinor, event.BizUpFeeMinor, event.MerchantChargeMinor)
	}
	var wallet wallets.Wallet
	if err := db.Where("business_id = ?", businessID).First(&wallet).Error; err != nil {
		t.Fatal(err)
	}
	if wallet.BalanceMinor != 99_580 {
		t.Fatalf("wallet balance = %d, want 99580", wallet.BalanceMinor)
	}
	var txn wallets.Transaction
	if err := db.Where("business_id = ? AND reference = ?", businessID, "usage_"+event.ID.String()).First(&txn).Error; err != nil {
		t.Fatalf("usage transaction missing: %v", err)
	}
	if txn.AmountMinor != 420 || txn.Direction != wallets.DirectionDebit {
		t.Fatalf("transaction = %d %s", txn.AmountMinor, txn.Direction)
	}

	duplicate, err := service.RecordUsage(context.Background(), UsageInput{
		BusinessID: businessID, ServiceKey: DefaultServiceAI, Provider: provider, Model: "test-model",
		InputTokens: 1000, OutputTokens: 1000, IdempotencyKey: event.IdempotencyKey, OccurredAt: time.Now().UTC(),
	})
	if err != nil || duplicate.ID != event.ID {
		t.Fatalf("duplicate usage should return original event: %v", err)
	}
	if err := db.Where("business_id = ?", businessID).First(&wallet).Error; err != nil {
		t.Fatal(err)
	}
	if wallet.BalanceMinor != 99_580 {
		t.Fatalf("duplicate debit changed wallet to %d", wallet.BalanceMinor)
	}
}

func TestSubscriptionsAreIndependentPerBusiness(t *testing.T) {
	service, db, firstBusinessID := newBillingFixture(t, 1_000_000, nil, nil)
	var ownerMember models.BusinessMember
	if err := db.Where("business_id = ? AND role = ?", firstBusinessID, models.BusinessRoleOwner).First(&ownerMember).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	second := models.Business{Name: "Second workspace " + uuid.NewString()[:8], BusinessType: "retail", Country: "NG", Currency: "NGN", Status: models.BusinessStatusActive}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("create second business: %v", err)
	}
	t.Cleanup(func() {
		db.Exec("DELETE FROM business_subscriptions WHERE business_id = ?", second.ID)
		db.Exec("DELETE FROM business_members WHERE business_id = ?", second.ID)
		db.Exec("DELETE FROM business_wallets WHERE business_id = ?", second.ID)
		db.Exec("DELETE FROM businesses WHERE id = ?", second.ID)
	})
	joinedAt := time.Now().UTC()
	if err := db.Create(&models.BusinessMember{
		UserID: ownerMember.UserID, BusinessID: second.ID,
		Role: models.BusinessRoleOwner, Status: models.MembershipStatusActive, JoinedAt: &joinedAt,
	}).Error; err != nil {
		t.Fatalf("create second owner membership: %v", err)
	}
	var plan SubscriptionPlan
	if err := db.Where("slug = ?", "growth").First(&plan).Error; err != nil {
		t.Fatalf("load seeded plan: %v", err)
	}
	subscription, err := service.StartTrial(context.Background(), ownerMember.UserID, firstBusinessID, plan.ID)
	if err != nil {
		t.Fatalf("start trial: %v", err)
	}
	secondSubscription, err := service.CurrentSubscription(context.Background(), second.ID)
	if err != nil {
		t.Fatalf("load subscription from second business: %v", err)
	}
	if secondSubscription != nil {
		t.Fatalf("second business inherited subscription %s from the first business", secondSubscription.ID)
	}
	limit, planName, subscribed, err := service.WorkspaceAllowance(context.Background(), ownerMember.UserID)
	if err != nil {
		t.Fatalf("workspace allowance: %v", err)
	}
	if limit != 3 || planName != "Growth" || !subscribed {
		t.Fatalf("allowance = limit %d plan %q subscribed %v, want 3/Growth/true", limit, planName, subscribed)
	}
	ownTrial, err := service.StartTrial(context.Background(), ownerMember.UserID, second.ID, plan.ID)
	if err != nil {
		t.Fatalf("start trial on second business: %v", err)
	}
	if ownTrial.BusinessID != second.ID || ownTrial.ID == subscription.ID {
		t.Fatalf("second business trial = %+v, want its own subscription", ownTrial)
	}
	entries, err := service.Entitlements(context.Background(), firstBusinessID)
	if err != nil {
		t.Fatalf("first business entitlements: %v", err)
	}
	if !entries.Subscribed || entries.BusinessID != firstBusinessID {
		t.Fatalf("first business entitlements = %+v", entries)
	}
}

func TestTrialStartsFreeThenRenewsFromWallet(t *testing.T) {
	service, db, businessID := newBillingFixture(t, 1_000_000, nil, nil)
	var plan SubscriptionPlan
	if err := db.Where("slug = ?", "growth").First(&plan).Error; err != nil {
		t.Fatalf("load seeded plan: %v", err)
	}

	sub, err := service.StartTrial(context.Background(), uuid.New(), businessID, plan.ID)
	if err != nil {
		t.Fatalf("start trial: %v", err)
	}
	if sub.Status != SubscriptionTrialing || sub.TrialEndsAt == nil {
		t.Fatalf("trial subscription = %+v", sub)
	}
	if remaining := time.Until(*sub.TrialEndsAt); remaining < 71*time.Hour || remaining > 73*time.Hour {
		t.Fatalf("trial duration = %v, want 3 days", remaining)
	}
	var wallet wallets.Wallet
	if err := db.Where("business_id = ?", businessID).First(&wallet).Error; err != nil {
		t.Fatal(err)
	}
	if wallet.BalanceMinor != 1_000_000 {
		t.Fatalf("trial debited the wallet: balance = %d", wallet.BalanceMinor)
	}
	if _, err := service.StartTrial(context.Background(), uuid.New(), businessID, plan.ID); err == nil {
		t.Fatal("a second trial was allowed for the same workspace")
	}

	past := time.Now().UTC().Add(-time.Minute)
	if err := db.Model(&BusinessSubscription{}).Where("id = ?", sub.ID).Updates(map[string]any{
		"trial_ends_at": past, "current_period_end": past, "next_billing_date": past,
	}).Error; err != nil {
		t.Fatal(err)
	}
	charged, failed := service.RunRenewalPass(context.Background(), 10)
	if charged != 1 || failed != 0 {
		t.Fatalf("renewal pass charged=%d failed=%d, want 1/0", charged, failed)
	}
	if err := db.Where("business_id = ?", businessID).First(&wallet).Error; err != nil {
		t.Fatal(err)
	}
	if wallet.BalanceMinor != 1_000_000-plan.PriceMinor {
		t.Fatalf("wallet after renewal = %d, want %d", wallet.BalanceMinor, 1_000_000-plan.PriceMinor)
	}
	if err := db.Where("id = ?", sub.ID).First(&sub).Error; err != nil {
		t.Fatal(err)
	}
	if sub.Status != SubscriptionActive {
		t.Fatalf("subscription after trial = %s, want active", sub.Status)
	}
}

func TestInsufficientBalanceDoesNotDebitOrCreateUsage(t *testing.T) {
	service, db, businessID := newBillingFixture(t, 100, nil, []PricingRule{{ServiceKey: DefaultServiceWorkflow, MarkupType: "fixed", FixedFeeMinor: 300, Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true}})
	_, err := service.RecordUsage(context.Background(), UsageInput{BusinessID: businessID, ServiceKey: DefaultServiceWorkflow, Provider: "bizup", IdempotencyKey: "workflow_" + uuid.NewString()})
	var insufficient *InsufficientBalanceError
	if !errors.As(err, &insufficient) {
		t.Fatalf("error = %v, want insufficient balance", err)
	}
	if insufficient.RequiredMinor != 300 || insufficient.AvailableMinor != 100 {
		t.Fatalf("shortfall = %d/%d", insufficient.RequiredMinor, insufficient.AvailableMinor)
	}
	var count int64
	db.Model(&UsageEvent{}).Where("business_id = ?", businessID).Count(&count)
	if count != 0 {
		t.Fatalf("usage event created despite insufficient funds: %d", count)
	}
	var wallet wallets.Wallet
	db.Where("business_id = ?", businessID).First(&wallet)
	if wallet.BalanceMinor != 100 {
		t.Fatalf("wallet changed to %d", wallet.BalanceMinor)
	}
}

func TestReservationSettlementReleasesUnusedHold(t *testing.T) {
	service, db, businessID := newBillingFixture(t, 1000, nil, []PricingRule{{ServiceKey: DefaultServiceWorkflow, MarkupType: "fixed", FixedFeeMinor: 300, Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true}})
	ref := "reserve_" + uuid.NewString()
	if _, err := service.Reserve(context.Background(), businessID, ref, 500, time.Hour); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if _, err := service.RecordUsage(context.Background(), UsageInput{BusinessID: businessID, ServiceKey: DefaultServiceWorkflow, Provider: "bizup", IdempotencyKey: ref}); err != nil {
		t.Fatalf("settle reservation: %v", err)
	}
	var wallet wallets.Wallet
	db.Where("business_id = ?", businessID).First(&wallet)
	if wallet.BalanceMinor != 700 || wallet.ReservedMinor != 0 {
		t.Fatalf("wallet = balance %d reserved %d, want 700/0", wallet.BalanceMinor, wallet.ReservedMinor)
	}
	var reservation WalletReservation
	db.Where("business_id = ? AND usage_reference = ?", businessID, ref).First(&reservation)
	if reservation.Status != ReservationSettled || reservation.SettledAmountMinor != 300 || reservation.ReleasedAmountMinor != 200 {
		t.Fatalf("reservation = %+v", reservation)
	}
}

func TestPostpaidUsageInvoiceAndIdempotentPayment(t *testing.T) {
	service, db, businessID := newBillingFixture(t, 0, nil, []PricingRule{{ServiceKey: DefaultServiceWorkflow, Provider: "bizup", MarkupType: "fixed", FixedFeeMinor: 300, Currency: "NGN", EffectiveFrom: time.Now().Add(-48 * time.Hour), Active: true}})
	account := CreditAccount{BusinessID: businessID, CreditLimitMinor: 1000, AvailableCreditMinor: 1000, OutstandingMinor: 0, Status: CreditActive, BillingCycle: "monthly", PaymentTermsDays: 7}
	if err := db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-24 * time.Hour)
	event, err := service.RecordUsage(context.Background(), UsageInput{BusinessID: businessID, ServiceKey: DefaultServiceWorkflow, Provider: "bizup", IdempotencyKey: "workflow_" + uuid.NewString(), OccurredAt: start.Add(time.Hour)})
	if err != nil {
		t.Fatalf("postpaid usage: %v", err)
	}
	if event.SettlementMethod != SettlementPostpaid {
		t.Fatalf("settlement = %s, want postpaid", event.SettlementMethod)
	}
	db.Where("business_id = ?", businessID).First(&account)
	if account.OutstandingMinor != 300 || account.AvailableCreditMinor != 700 {
		t.Fatalf("credit = outstanding %d available %d", account.OutstandingMinor, account.AvailableCreditMinor)
	}
	inv, err := service.GenerateInvoice(context.Background(), businessID, start, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("generate invoice: %v", err)
	}
	if inv.TotalMinor != 300 || inv.OutstandingAmountMinor != 300 {
		t.Fatalf("invoice total %d outstanding %d", inv.TotalMinor, inv.OutstandingAmountMinor)
	}
	if err := db.Model(&wallets.Wallet{}).Where("business_id = ?", businessID).Update("balance_minor", 1000).Error; err != nil {
		t.Fatalf("fund wallet: %v", err)
	}
	key := "pay_" + uuid.NewString()
	paid, err := service.PayInvoice(context.Background(), businessID, inv.ID, 300, key)
	if err != nil {
		t.Fatalf("pay invoice: %v", err)
	}
	if paid.Status != InvoicePaid || paid.OutstandingAmountMinor != 0 || paid.PaidAmountMinor != 300 {
		t.Fatalf("paid invoice = %+v", paid)
	}
	again, err := service.PayInvoice(context.Background(), businessID, inv.ID, 300, key)
	if err != nil || again.PaidAmountMinor != 300 {
		t.Fatalf("duplicate payment = %+v, %v", again, err)
	}
	var wallet wallets.Wallet
	db.Where("business_id = ?", businessID).First(&wallet)
	if wallet.BalanceMinor != 700 {
		t.Fatalf("wallet after invoice payment = %d, want 700", wallet.BalanceMinor)
	}
}

func TestWhatsAppManagedAllowanceAndMerchantDirectMode(t *testing.T) {
	provider := "meta"
	card := ProviderRateCard{Provider: provider, ServiceKey: "whatsapp_service", CountryCode: "ZZ", Currency: "NGN",
		UnitRateNanos: 500_000_000, EffectiveFrom: time.Now().Add(-time.Hour), Active: true, SourceReference: "wa-test-" + uuid.NewString()}
	service, db, businessID := newBillingFixture(t, 10_000, []ProviderRateCard{card}, []PricingRule{{ServiceKey: "whatsapp_service", Provider: provider, MarkupType: "percentage", MarkupBPS: 500, Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true}})
	connection := models.ChannelConnection{BusinessID: businessID, ChannelType: models.ChannelTypeWhatsApp, Provider: "meta", PhoneNumber: "+2348000000000", Status: models.ChannelConnectionStatusConnected}
	if err := db.Create(&connection).Error; err != nil {
		t.Fatal(err)
	}
	actor := models.User{FirstName: "Billing", LastName: "Admin", Email: "billing-" + uuid.NewString() + "@example.test"}
	if err := db.Create(&actor).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("actor_user_id = ?", actor.ID).Delete(&AuditLog{})
		db.Delete(&actor)
	})
	if _, err := service.UpdateWhatsAppBillingSetting(context.Background(), actor.ID, businessID, connection.ID, "managed", 1, "ZZ"); err != nil {
		t.Fatalf("set managed mode: %v", err)
	}
	first := &models.ChannelMessageDelivery{BusinessID: businessID, ConnectionID: connection.ID, ProviderMessageID: "wamid.free", MessageCategory: "service"}
	if err := service.RecordWhatsAppDelivery(context.Background(), first, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	second := &models.ChannelMessageDelivery{BusinessID: businessID, ConnectionID: connection.ID, ProviderMessageID: "wamid.paid", MessageCategory: "service"}
	if err := service.RecordWhatsAppDelivery(context.Background(), second, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := service.RecordWhatsAppDelivery(context.Background(), second, time.Now().UTC()); err != nil {
		t.Fatalf("duplicate delivery should be idempotent: %v", err)
	}
	var events []UsageEvent
	db.Where("business_id = ?", businessID).Order("provider_reference").Find(&events)
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0].MerchantChargeMinor != 0 || events[0].ProviderCostNGNMinor != 0 {
		t.Fatalf("free allowance event charged: %+v", events[0])
	}
	if events[1].ProviderCostNGNMinor != 50 || events[1].BizUpFeeMinor != 3 || events[1].MerchantChargeMinor != 53 {
		t.Fatalf("paid service pricing = %+v", events[1])
	}

	if _, err := service.UpdateWhatsAppBillingSetting(context.Background(), actor.ID, businessID, connection.ID, "merchant_direct", 1, "ZZ"); err != nil {
		t.Fatal(err)
	}
	direct := &models.ChannelMessageDelivery{BusinessID: businessID, ConnectionID: connection.ID, ProviderMessageID: "wamid.direct", MessageCategory: "marketing"}
	if err := service.RecordWhatsAppDelivery(context.Background(), direct, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var count int64
	db.Model(&UsageEvent{}).Where("business_id = ?", businessID).Count(&count)
	if count != 2 {
		t.Fatalf("merchant-direct delivery created usage; count = %d", count)
	}
}

func TestWorkflowEmailAndShippingUseSeparateProviderCosts(t *testing.T) {
	provider := "carrier-" + uuid.NewString()[:8]
	emailProvider := "brevo-test-" + uuid.NewString()[:8]
	emailCard := ProviderRateCard{Provider: emailProvider, ServiceKey: DefaultServiceEmail, Currency: "NGN",
		UnitRateNanos: 2_700_000_000, EffectiveFrom: time.Now().Add(-time.Hour), Active: true, SourceReference: "email-test-" + uuid.NewString()}
	service, db, businessID := newBillingFixture(t, 1_000_000, []ProviderRateCard{emailCard}, []PricingRule{
		{ServiceKey: DefaultServiceWorkflow, Provider: "bizup", MarkupType: "fixed", FixedFeeMinor: 300, Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true},
		{ServiceKey: DefaultServiceShipping, Provider: provider, MarkupType: "percentage", MarkupBPS: 400, Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true},
		{ServiceKey: DefaultServiceEmail, Provider: emailProvider, MarkupType: "percentage", MarkupBPS: 2000, Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true},
	})
	execID := uuid.New()
	if err := service.RecordWorkflowExecution(context.Background(), businessID, execID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := service.RecordWorkflowExecution(context.Background(), businessID, execID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := service.RecordEmailDelivery(context.Background(), businessID, emailProvider, "email-msg-1", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := service.RecordShippingBooking(context.Background(), businessID, provider, "booking-1", 10_000, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var events []UsageEvent
	db.Where("business_id = ?", businessID).Order("service_key").Find(&events)
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3 (workflow, email, shipping)", len(events))
	}
	byService := map[string]UsageEvent{}
	for _, event := range events {
		byService[event.ServiceKey] = event
	}
	if got := byService[DefaultServiceWorkflow]; got.ProviderCostNGNMinor != 0 || got.MerchantChargeMinor != 300 {
		t.Fatalf("workflow = %+v", got)
	}
	if got := byService[DefaultServiceEmail]; got.ProviderCostNGNMinor != 270 || got.BizUpFeeMinor != 54 || got.MerchantChargeMinor != 324 {
		t.Fatalf("email = %+v", got)
	}
	if got := byService[DefaultServiceShipping]; got.ProviderCostNGNMinor != 10_000 || got.BizUpFeeMinor != 400 || got.MerchantChargeMinor != 10_400 {
		t.Fatalf("shipping = %+v", got)
	}
}
