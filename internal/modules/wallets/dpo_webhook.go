package wallets

import (
	"context"
	"encoding/xml"
	"fmt"
	"strings"
)

type dpoWebhookPayload struct {
	CompanyRef       string `xml:"CompanyRef"`
	TransToken       string `xml:"TransToken"`
	TransactionToken string `xml:"TransactionToken"`
}

// HandleDPOWebhook accepts DPO's push notification, then verifies the reference
// directly with DPO before touching the ledger. DPO callbacks are not signed.
func (s *Service) HandleDPOWebhook(ctx context.Context, body []byte) error {
	var payload dpoWebhookPayload
	if err := xml.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("decode DPO webhook: %w", err)
	}
	reference := strings.TrimSpace(payload.CompanyRef)
	if reference == "" {
		return nil
	}
	intent, err := s.repo.TransactionByReference(ctx, reference)
	if err != nil {
		if strings.HasPrefix(reference, "subchk_") && s.paymentFallback != nil {
			return s.paymentFallback(ctx, "dpo", reference)
		}
		return nil
	}
	if intent.Kind != KindFunding {
		return nil
	}
	gateway := s.gatewayFor("dpo")
	if gateway == nil || !gateway.Configured() {
		return fmt.Errorf("DPO Pay is not configured")
	}
	payment, err := gateway.Verify(ctx, reference)
	if err != nil {
		return fmt.Errorf("verify DPO payment: %w", err)
	}
	if payment.Status != "success" {
		return nil
	}
	_, _, err = s.settle(ctx, reference, payment)
	return err
}
