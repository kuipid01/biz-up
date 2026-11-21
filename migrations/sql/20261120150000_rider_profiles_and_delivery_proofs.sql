-- +goose Up
ALTER TABLE automation_riders
    ADD COLUMN IF NOT EXISTS photo_url text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS vehicle_type varchar(24) NOT NULL DEFAULT 'bike',
    ADD COLUMN IF NOT EXISTS vehicle_plate varchar(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS vehicle_description varchar(120) NOT NULL DEFAULT '';

ALTER TABLE order_deliveries
    ADD COLUMN IF NOT EXISTS pickup_proof_url text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS pickup_proof_at timestamptz,
    ADD COLUMN IF NOT EXISTS delivery_proof_url text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS delivery_proof_at timestamptz;

-- +goose Down
ALTER TABLE order_deliveries
    DROP COLUMN IF EXISTS delivery_proof_at,
    DROP COLUMN IF EXISTS delivery_proof_url,
    DROP COLUMN IF EXISTS pickup_proof_at,
    DROP COLUMN IF EXISTS pickup_proof_url;

ALTER TABLE automation_riders
    DROP COLUMN IF EXISTS vehicle_description,
    DROP COLUMN IF EXISTS vehicle_plate,
    DROP COLUMN IF EXISTS vehicle_type,
    DROP COLUMN IF EXISTS photo_url;