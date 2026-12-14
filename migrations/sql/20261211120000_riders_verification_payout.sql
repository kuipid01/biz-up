-- +goose Up

-- A rider is only eligible for orders after they tap the one-time opt-in
-- button. The timestamp is the proof; a rider row without it stays ineligible.
ALTER TABLE automation_riders
    ADD COLUMN IF NOT EXISTS verified_at          TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS verification_sent_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS payout_rule          VARCHAR(16) NOT NULL DEFAULT 'flat',
    ADD COLUMN IF NOT EXISTS payout_flat_minor    BIGINT      NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS payout_per_km_minor  BIGINT      NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_assigned_at     TIMESTAMPTZ;

-- Riders that already work for the store keep their access. The opt-in rule
-- applies to riders added after this migration.
UPDATE automation_riders
   SET verified_at = COALESCE(verified_at, created_at)
 WHERE verified_at IS NULL;

-- The payout is what the store pays a rider. It is separate from the customer
-- fee, which stays at store level.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_automation_riders_payout'
    ) THEN
        ALTER TABLE automation_riders
            ADD CONSTRAINT chk_automation_riders_payout
            CHECK (payout_rule IN ('flat', 'per_km', 'ask'));
    END IF;
END $$;
-- +goose StatementEnd

-- How a new delivery finds a rider: rotate fairly, choose the closest, or ask
-- riders in turn until one accepts.
ALTER TABLE delivery_settings
    ADD COLUMN IF NOT EXISTS assignment_rule VARCHAR(16) NOT NULL DEFAULT 'round_robin';

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_delivery_settings_assignment'
    ) THEN
        ALTER TABLE delivery_settings
            ADD CONSTRAINT chk_delivery_settings_assignment
            CHECK (assignment_rule IN ('round_robin', 'nearest', 'broadcast'));
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX IF NOT EXISTS idx_automation_riders_phone
    ON automation_riders (phone)
    WHERE deleted_at IS NULL;

-- +goose Down

DROP INDEX IF EXISTS idx_automation_riders_phone;

ALTER TABLE delivery_settings DROP CONSTRAINT IF EXISTS chk_delivery_settings_assignment;
ALTER TABLE delivery_settings DROP COLUMN IF EXISTS assignment_rule;

ALTER TABLE automation_riders DROP CONSTRAINT IF EXISTS chk_automation_riders_payout;

ALTER TABLE automation_riders
    DROP COLUMN IF EXISTS last_assigned_at,
    DROP COLUMN IF EXISTS payout_per_km_minor,
    DROP COLUMN IF EXISTS payout_flat_minor,
    DROP COLUMN IF EXISTS payout_rule,
    DROP COLUMN IF EXISTS verification_sent_at,
    DROP COLUMN IF EXISTS verified_at;
