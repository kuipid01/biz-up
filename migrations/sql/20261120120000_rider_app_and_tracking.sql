-- +goose Up
ALTER TABLE order_deliveries
    ADD COLUMN IF NOT EXISTS current_latitude double precision,
    ADD COLUMN IF NOT EXISTS current_longitude double precision,
    ADD COLUMN IF NOT EXISTS location_accuracy_m double precision,
    ADD COLUMN IF NOT EXISTS location_updated_at timestamptz,
    ADD COLUMN IF NOT EXISTS eta_minutes integer,
    ADD COLUMN IF NOT EXISTS eta_updated_at timestamptz;

CREATE TABLE IF NOT EXISTS rider_access_grants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses(id) ON UPDATE CASCADE ON DELETE CASCADE,
    rider_id uuid NOT NULL REFERENCES automation_riders(id) ON UPDATE CASCADE ON DELETE CASCADE,
    token_hash char(64) NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_used_at timestamptz,
    created_by_user_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_rider_access_grants_rider ON rider_access_grants(business_id, rider_id, created_at DESC);

CREATE TABLE IF NOT EXISTS rider_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    access_grant_id uuid NOT NULL REFERENCES rider_access_grants(id) ON UPDATE CASCADE ON DELETE CASCADE,
    business_id uuid NOT NULL REFERENCES businesses(id) ON UPDATE CASCADE ON DELETE CASCADE,
    rider_id uuid NOT NULL REFERENCES automation_riders(id) ON UPDATE CASCADE ON DELETE CASCADE,
    token_hash char(64) NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_rider_sessions_rider ON rider_sessions(business_id, rider_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS rider_sessions;
DROP TABLE IF EXISTS rider_access_grants;
ALTER TABLE order_deliveries
    DROP COLUMN IF EXISTS eta_updated_at,
    DROP COLUMN IF EXISTS eta_minutes,
    DROP COLUMN IF EXISTS location_updated_at,
    DROP COLUMN IF EXISTS location_accuracy_m,
    DROP COLUMN IF EXISTS current_longitude,
    DROP COLUMN IF EXISTS current_latitude;