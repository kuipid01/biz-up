package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// RecordWorkflowExecution charges one completed merchant workflow execution.
// The execution ID makes retries and duplicate triggers idempotent.
func (s *Service) RecordWorkflowExecution(ctx context.Context, businessID, executionID uuid.UUID, occurredAt time.Time) error {
	zero := int64(0)
	_, err := s.RecordUsage(ctx, UsageInput{
		BusinessID: businessID, ServiceKey: DefaultServiceWorkflow, Provider: "bizup",
		ProviderReference: executionID.String(), Quantity: 1, Unit: "execution",
		ProviderCostNanos: &zero, ProviderCurrency: s.cfg.Currency,
		IdempotencyKey:    "workflow_" + executionID.String(),
		RelatedEntityType: "workflow_execution", RelatedEntityID: executionID.String(),
		OccurredAt: occurredAt,
	})
	return err
}

// RecordEmailDelivery bills a successfully delivered email. Email is a flat-fee
// service: the merchant pays the configured "email_delivery" fixed rule, so no
// provider cost is passed through and no provider rate card is needed. (Without
// an explicit cost, RecordUsage would demand one and refuse to bill a freshly
// migrated workspace at all.)
func (s *Service) RecordEmailDelivery(ctx context.Context, businessID uuid.UUID, provider, providerMessageID string, occurredAt time.Time) error {
	if providerMessageID == "" {
		return fmt.Errorf("email provider message ID is required for billing")
	}
	zero := int64(0)
	_, err := s.RecordUsage(ctx, UsageInput{
		BusinessID: businessID, ServiceKey: DefaultServiceEmail, Provider: provider,
		ProviderReference: providerMessageID, Quantity: 1, Unit: "email",
		ProviderCostNanos: &zero, ProviderCurrency: s.cfg.Currency,
		IdempotencyKey:    "email_" + providerMessageID,
		RelatedEntityType: "email_delivery", RelatedEntityID: providerMessageID,
		OccurredAt: occurredAt,
	})
	return err
}

func shippingUsageInput(businessID uuid.UUID, provider, bookingReference string, carrierCostMinor int64, currency string, occurredAt time.Time) (UsageInput, error) {
	if carrierCostMinor < 0 {
		return UsageInput{}, fmt.Errorf("shipping cost cannot be negative")
	}
	providerNanos := providerNanosFromMinor(carrierCostMinor, currency)
	return UsageInput{
		BusinessID: businessID, ServiceKey: DefaultServiceShipping, Provider: provider,
		ProviderReference: bookingReference, Quantity: 1, Unit: "shipment",
		ProviderCostNanos: &providerNanos, ProviderCurrency: currency,
		IdempotencyKey:    "shipping_" + provider + "_" + bookingReference,
		RelatedEntityType: "shipping_booking", RelatedEntityID: bookingReference,
		OccurredAt: occurredAt,
	}, nil
}

// QuoteShippingBooking returns the merchant charge for a carrier cost using the
// same configured rate card and pricing rule as settlement.
func (s *Service) QuoteShippingBooking(ctx context.Context, businessID uuid.UUID, provider, bookingReference string, carrierCostMinor int64, occurredAt time.Time) (*Quote, error) {
	in, err := shippingUsageInput(businessID, provider, bookingReference, carrierCostMinor, s.cfg.Currency, occurredAt)
	if err != nil {
		return nil, err
	}
	return s.Quote(ctx, in)
}

// RecordShippingBooking prices a completed carrier booking. The carrier charge
// is the provider cost; Biztika's configured percentage is the only revenue.
func (s *Service) RecordShippingBooking(ctx context.Context, businessID uuid.UUID, provider, bookingReference string, carrierCostMinor int64, occurredAt time.Time) error {
	in, err := shippingUsageInput(businessID, provider, bookingReference, carrierCostMinor, s.cfg.Currency, occurredAt)
	if err != nil {
		return err
	}
	_, err = s.RecordUsage(ctx, in)
	return err
}
