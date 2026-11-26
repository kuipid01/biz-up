-- +goose Up
-- Canonical record of a carrier booking. Until this existed a booked parcel was
-- only visible inside a workflow node output, so a carrier status webhook had
-- nothing to update and the shipping page had nothing to list.
CREATE TABLE IF NOT EXISTS shipments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses(id) ON UPDATE CASCADE ON DELETE CASCADE,
    order_id uuid REFERENCES orders(id) ON UPDATE CASCADE ON DELETE SET NULL,
    provider_slug varchar(64) NOT NULL,
    provider_order_id varchar(128) NOT NULL,
    status varchar(40) NOT NULL DEFAULT 'pending',
    courier varchar(120) NOT NULL DEFAULT '',
    tracking_number varchar(120) NOT NULL DEFAULT '',
    tracking_url text NOT NULL DEFAULT '',
    cost_minor bigint NOT NULL DEFAULT 0,
    quoted_minor bigint NOT NULL DEFAULT 0,
    wallet_charge_minor bigint NOT NULL DEFAULT 0,
    currency varchar(8) NOT NULL DEFAULT '',
    tracking_snapshot jsonb,
    booked_at timestamptz,
    last_tracked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_shipments_provider_order ON shipments(provider_slug, provider_order_id);
CREATE INDEX IF NOT EXISTS idx_shipments_business_created ON shipments(business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_shipments_status ON shipments(business_id, status);
CREATE INDEX IF NOT EXISTS idx_shipments_order ON shipments(order_id) WHERE order_id IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS shipments;
