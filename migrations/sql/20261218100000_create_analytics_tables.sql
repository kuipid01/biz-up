-- +goose Up

-- Order lifecycle timestamps and refund tracking so revenue, cancellations,
-- refunds and fulfillment analytics reflect exact event times rather than
-- overloaded updated_at values.
ALTER TABLE orders
    ADD COLUMN IF NOT EXISTS paid_at timestamptz,
    ADD COLUMN IF NOT EXISTS cancelled_at timestamptz,
    ADD COLUMN IF NOT EXISTS refunded_at timestamptz,
    ADD COLUMN IF NOT EXISTS fulfilled_at timestamptz,
    ADD COLUMN IF NOT EXISTS completed_at timestamptz,
    ADD COLUMN IF NOT EXISTS refunded_amount_minor bigint NOT NULL DEFAULT 0 CHECK (refunded_amount_minor >= 0);

-- Safe historical backfill using updated_at when the row is already in a terminal state.
UPDATE orders
SET paid_at = COALESCE(paid_at, updated_at)
WHERE payment_status = 'paid' AND paid_at IS NULL;

UPDATE orders
SET refunded_at = COALESCE(refunded_at, updated_at),
    refunded_amount_minor = CASE WHEN refunded_amount_minor = 0 THEN total ELSE refunded_amount_minor END
WHERE payment_status = 'refunded' AND refunded_at IS NULL;

UPDATE orders
SET cancelled_at = COALESCE(cancelled_at, updated_at)
WHERE order_status = 'cancelled' AND cancelled_at IS NULL;

UPDATE orders
SET fulfilled_at = COALESCE(fulfilled_at, updated_at)
WHERE fulfillment_status = 'fulfilled' AND fulfilled_at IS NULL;

UPDATE orders
SET completed_at = COALESCE(completed_at, updated_at)
WHERE order_status = 'completed' AND completed_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_orders_business_created
    ON orders (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_orders_business_currency_created
    ON orders (business_id, currency, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_orders_business_conversation
    ON orders (business_id, conversation_id)
    WHERE conversation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_order_items_product
    ON order_items (product_id, variant_id);
CREATE INDEX IF NOT EXISTS idx_conversation_messages_conv_role_created
    ON conversation_messages (conversation_id, sender_role, created_at ASC);

-- Incremental daily aggregates per business, local calendar date, and currency.
CREATE TABLE IF NOT EXISTS analytics_daily_snapshots (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    metric_date date NOT NULL,
    currency varchar(3) NOT NULL,
    timezone varchar(64) NOT NULL DEFAULT 'UTC',
    orders_count integer NOT NULL DEFAULT 0,
    paid_orders_count integer NOT NULL DEFAULT 0,
    pending_orders_count integer NOT NULL DEFAULT 0,
    cancelled_orders_count integer NOT NULL DEFAULT 0,
    refunded_orders_count integer NOT NULL DEFAULT 0,
    fulfilled_orders_count integer NOT NULL DEFAULT 0,
    completed_orders_count integer NOT NULL DEFAULT 0,
    gross_order_value_minor bigint NOT NULL DEFAULT 0,
    paid_revenue_minor bigint NOT NULL DEFAULT 0,
    refunded_amount_minor bigint NOT NULL DEFAULT 0,
    discount_minor bigint NOT NULL DEFAULT 0,
    delivery_fee_minor bigint NOT NULL DEFAULT 0,
    tax_minor bigint NOT NULL DEFAULT 0,
    outstanding_minor bigint NOT NULL DEFAULT 0,
    items_sold_count integer NOT NULL DEFAULT 0,
    new_customers_count integer NOT NULL DEFAULT 0,
    returning_customers_count integer NOT NULL DEFAULT 0,
    conversations_count integer NOT NULL DEFAULT 0,
    unanswered_conversations_count integer NOT NULL DEFAULT 0,
    conversation_orders_count integer NOT NULL DEFAULT 0,
    deliveries_count integer NOT NULL DEFAULT 0,
    delivered_count integer NOT NULL DEFAULT 0,
    failed_deliveries_count integer NOT NULL DEFAULT 0,
    avg_fulfillment_seconds integer,
    avg_first_response_seconds integer,
    computed_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_analytics_daily_business_date_currency UNIQUE (business_id, metric_date, currency)
);

CREATE INDEX IF NOT EXISTS idx_analytics_daily_lookup
    ON analytics_daily_snapshots (business_id, currency, metric_date DESC);

-- Immutable Business Recap snapshots (monthly, quarterly, annual).
CREATE TABLE IF NOT EXISTS analytics_recaps (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    period_type varchar(16) NOT NULL CHECK (period_type IN ('month', 'quarter', 'year')),
    period_key varchar(16) NOT NULL,
    period_start timestamptz NOT NULL,
    period_end timestamptz NOT NULL,
    currency varchar(3) NOT NULL,
    timezone varchar(64) NOT NULL DEFAULT 'UTC',
    status varchar(20) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'generating', 'ready', 'failed')),
    snapshot_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    narrative_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    storyboard_json jsonb NOT NULL DEFAULT '[]'::jsonb,
    script_text text NOT NULL DEFAULT '',
    audio_url text NOT NULL DEFAULT '',
    video_url text NOT NULL DEFAULT '',
    video_duration_seconds integer NOT NULL DEFAULT 0,
    share_token_hash char(64) NOT NULL DEFAULT '',
    share_expires_at timestamptz,
    generated_at timestamptz,
    notified_at timestamptz,
    error_message text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_analytics_recaps_business_period UNIQUE (business_id, period_type, period_key)
);

CREATE INDEX IF NOT EXISTS idx_analytics_recaps_business_created
    ON analytics_recaps (business_id, period_start DESC);
CREATE INDEX IF NOT EXISTS idx_analytics_recaps_share_hash
    ON analytics_recaps (share_token_hash)
    WHERE share_token_hash <> '';

-- Grounded AI business intelligence query audit log.
CREATE TABLE IF NOT EXISTS analytics_ai_queries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    user_id uuid REFERENCES users (id) ON UPDATE CASCADE ON DELETE SET NULL,
    question text NOT NULL,
    period_key varchar(64) NOT NULL DEFAULT '',
    currency varchar(3) NOT NULL DEFAULT 'NGN',
    response_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    provider varchar(40) NOT NULL DEFAULT '',
    model varchar(120) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_analytics_ai_queries_business
    ON analytics_ai_queries (business_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS analytics_ai_queries;
DROP TABLE IF EXISTS analytics_recaps;
DROP TABLE IF EXISTS analytics_daily_snapshots;

DROP INDEX IF EXISTS idx_conversation_messages_conv_role_created;
DROP INDEX IF EXISTS idx_order_items_product;
DROP INDEX IF EXISTS idx_orders_business_conversation;
DROP INDEX IF EXISTS idx_orders_business_currency_created;
DROP INDEX IF EXISTS idx_orders_business_created;

ALTER TABLE orders
    DROP COLUMN IF EXISTS refunded_amount_minor,
    DROP COLUMN IF EXISTS completed_at,
    DROP COLUMN IF EXISTS fulfilled_at,
    DROP COLUMN IF EXISTS refunded_at,
    DROP COLUMN IF EXISTS cancelled_at,
    DROP COLUMN IF EXISTS paid_at;
