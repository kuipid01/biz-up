package automations

import (
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
)

func TestCODPolicyFailure(t *testing.T) {
	customerID := uuid.New()
	cases := []struct {
		name        string
		policy      assistant.CODPolicy
		total       int64
		zoneID      string
		customerID  uuid.UUID
		cancelled   bool
		wantAllowed bool
	}{
		{name: "unrestricted order allowed", total: 5000, customerID: customerID, wantAllowed: true},
		{name: "maximum is inclusive", policy: assistant.CODPolicy{MaxAmountMinor: 5000}, total: 5000, customerID: customerID, wantAllowed: true},
		{name: "above maximum rejected", policy: assistant.CODPolicy{MaxAmountMinor: 5000}, total: 5001, customerID: customerID},
		{name: "deposit requires manual handling", policy: assistant.CODPolicy{RequireDeposit: true}, total: 100, customerID: customerID},
		{name: "zone allowlist accepted", policy: assistant.CODPolicy{AllowedZoneIDs: []string{"zone-1"}}, zoneID: "zone-1", customerID: customerID, wantAllowed: true},
		{name: "zone allowlist rejected", policy: assistant.CODPolicy{AllowedZoneIDs: []string{"zone-1"}}, zoneID: "zone-2", customerID: customerID},
		{name: "repeat cancellation rejected", policy: assistant.CODPolicy{RestrictRepeatCancel: true}, customerID: customerID, cancelled: true},
		{name: "missing customer cannot bypass restriction", policy: assistant.CODPolicy{RestrictRepeatCancel: true}},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			reason := codPolicyFailure(test.policy, test.total, test.zoneID, test.customerID, test.cancelled)
			if gotAllowed := reason == ""; gotAllowed != test.wantAllowed {
				t.Fatalf("allowed = %t, want %t (reason: %q)", gotAllowed, test.wantAllowed, reason)
			}
		})
	}
}

func TestCODPolicyJSONDecoding(t *testing.T) {
	policy, err := codPolicyFromJSON(models.JSONB(`{
		"max_amount_minor": 125000,
		"require_deposit": true,
		"deposit_percent": 20,
		"allowed_zone_ids": ["zone-1"],
		"restrict_repeat_cancel": true
	}`))
	if err != nil {
		t.Fatalf("decode COD rules: %v", err)
	}
	if policy.MaxAmountMinor != 125000 || !policy.RequireDeposit ||
		policy.DepositPercent != 20 || len(policy.AllowedZoneIDs) != 1 ||
		policy.AllowedZoneIDs[0] != "zone-1" || !policy.RestrictRepeatCancel {
		t.Fatalf("unexpected decoded policy: %#v", policy)
	}

	if _, err := codPolicyFromJSON(models.JSONB(`{"allowed_zone_ids":[null]}`)); err == nil {
		t.Fatal("expected invalid allowed zone ID to be rejected")
	}
}
