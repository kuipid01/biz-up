-- +goose Up
CREATE TABLE IF NOT EXISTS order_deliveries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses(id) ON UPDATE CASCADE ON DELETE CASCADE,
    order_id uuid NOT NULL REFERENCES orders(id) ON UPDATE CASCADE ON DELETE CASCADE,
    rider_id uuid REFERENCES automation_riders(id) ON UPDATE CASCADE ON DELETE SET NULL,
    status varchar(24) NOT NULL DEFAULT 'unassigned',
    recipient varchar(120) NOT NULL DEFAULT '',
    phone varchar(50) NOT NULL DEFAULT '',
    address_line_1 varchar(255) NOT NULL,
    address_line_2 varchar(255) NOT NULL DEFAULT '',
    city varchar(100) NOT NULL DEFAULT '',
    state varchar(100) NOT NULL DEFAULT '',
    country varchar(100) NOT NULL DEFAULT '',
    postal_code varchar(32) NOT NULL DEFAULT '',
    fee_minor bigint NOT NULL DEFAULT 0,
    assigned_by uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE SET NULL,
    assigned_at timestamptz,
    accepted_at timestamptz,
    arrived_at timestamptz,
    picked_up_at timestamptz,
    in_transit_at timestamptz,
    delivered_at timestamptz,
    failed_at timestamptz,
    returned_at timestamptz,
    cancelled_at timestamptz,
    issue_reason varchar(80) NOT NULL DEFAULT '',
    issue_note text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_order_deliveries_order UNIQUE(order_id),
    CONSTRAINT chk_order_deliveries_status CHECK (status IN ('unassigned','assigned','accepted','arrived','picked_up','in_transit','delivered','failed','returned','cancelled'))
);
CREATE INDEX IF NOT EXISTS idx_order_deliveries_business_status ON order_deliveries(business_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_order_deliveries_rider ON order_deliveries(business_id, rider_id, status);
CREATE INDEX IF NOT EXISTS idx_order_deliveries_delivered_today ON order_deliveries(business_id, delivered_at) WHERE delivered_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS delivery_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    delivery_id uuid NOT NULL REFERENCES order_deliveries(id) ON UPDATE CASCADE ON DELETE CASCADE,
    business_id uuid NOT NULL REFERENCES businesses(id) ON UPDATE CASCADE ON DELETE CASCADE,
    previous_status varchar(24) NOT NULL DEFAULT '',
    new_status varchar(24) NOT NULL,
    event_type varchar(24) NOT NULL DEFAULT 'status',
    actor_type varchar(24) NOT NULL DEFAULT 'merchant',
    actor_id uuid REFERENCES users(id) ON UPDATE CASCADE ON DELETE SET NULL,
    rider_id uuid REFERENCES automation_riders(id) ON UPDATE CASCADE ON DELETE SET NULL,
    note text NOT NULL DEFAULT '',
    reason varchar(80) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_delivery_events_delivery_created ON delivery_events(delivery_id, created_at, id);

-- +goose Down
DROP TABLE IF EXISTS delivery_events;
DROP TABLE IF EXISTS order_deliveries;
