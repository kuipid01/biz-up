package billing

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func TestInvoiceAndUsageAreScopedToTheirBusiness(t *testing.T) {
	provider := "security-" + uuid.NewString()[:8]
	card := ProviderRateCard{Provider: provider, ServiceKey: DefaultServiceAI, ModelOrCategory: "security-model", Currency: "NGN",
		InputRateNanos: 1_000_000_000, OutputRateNanos: 1_000_000_000, EffectiveFrom: time.Now().Add(-time.Hour), Active: true, SourceReference: provider}
	rule := PricingRule{ServiceKey: DefaultServiceAI, Provider: provider, MarkupType: "percentage", MarkupBPS: 4000,
		Currency: "NGN", EffectiveFrom: time.Now().Add(-time.Hour), Active: true}
	serviceA, db, businessA := newBillingFixture(t, 100_000, []ProviderRateCard{card}, []PricingRule{rule})
	serviceB := New(NewRepository(db), serviceA.walletRepo, Config{Currency: "NGN"})
	_, _, businessB := newBillingFixture(t, 100_000, nil, nil)

	event, err := serviceA.RecordUsage(context.Background(), UsageInput{
		BusinessID: businessA, ServiceKey: DefaultServiceAI, Provider: provider, Model: "security-model",
		InputTokens: 100, OutputTokens: 100, IdempotencyKey: "sec_" + uuid.NewString(), OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("record usage: %v", err)
	}
	if _, err := serviceB.UsageDetail(context.Background(), businessB, event.ID); err == nil {
		t.Fatal("another business read a usage event it does not own")
	} else if status, ok := apperrors.HTTPStatus(err); !ok || status != http.StatusNotFound {
		t.Fatalf("cross-tenant usage error = %v, want not found", err)
	}

	invoice := &Invoice{
		BusinessID: businessA, InvoiceNumber: "SEC-" + uuid.NewString()[:12], Currency: "NGN",
		TotalMinor: 5000, OutstandingAmountMinor: 5000, Status: InvoiceIssued,
		PeriodStart: time.Now().Add(-24 * time.Hour), PeriodEnd: time.Now(),
	}
	if err := serviceA.repo.CreateInvoice(context.Background(), invoice); err != nil {
		t.Fatalf("create invoice: %v", err)
	}
	if _, err := serviceB.Invoice(context.Background(), businessB, invoice.ID); err == nil {
		t.Fatal("another business read an invoice it does not own")
	} else if status, ok := apperrors.HTTPStatus(err); !ok || status != http.StatusNotFound {
		t.Fatalf("cross-tenant invoice error = %v, want not found", err)
	}
	if got, err := serviceA.Invoice(context.Background(), businessA, invoice.ID); err != nil || got.ID != invoice.ID {
		t.Fatalf("owning business could not read its invoice: %v", err)
	}
}
