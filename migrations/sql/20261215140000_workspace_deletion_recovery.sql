-- +goose Up

ALTER TABLE businesses DROP CONSTRAINT IF EXISTS businesses_status;
ALTER TABLE businesses ADD CONSTRAINT businesses_status
    CHECK (status IN ('active', 'suspended', 'closed', 'pending_deletion'));

ALTER TABLE businesses ADD COLUMN IF NOT EXISTS deletion_requested_at timestamptz;
ALTER TABLE businesses ADD COLUMN IF NOT EXISTS deletion_scheduled_for timestamptz;
ALTER TABLE businesses ADD COLUMN IF NOT EXISTS deletion_requested_by uuid;

CREATE INDEX IF NOT EXISTS idx_businesses_deletion_scheduled_for
    ON businesses (deletion_scheduled_for)
    WHERE deletion_scheduled_for IS NOT NULL;

-- +goose Down

DROP INDEX IF EXISTS idx_businesses_deletion_scheduled_for;
ALTER TABLE businesses DROP COLUMN IF EXISTS deletion_requested_by;
ALTER TABLE businesses DROP COLUMN IF EXISTS deletion_scheduled_for;
ALTER TABLE businesses DROP COLUMN IF EXISTS deletion_requested_at;
ALTER TABLE businesses DROP CONSTRAINT IF EXISTS businesses_status;
ALTER TABLE businesses ADD CONSTRAINT businesses_status
    CHECK (status IN ('active', 'suspended', 'closed'));
