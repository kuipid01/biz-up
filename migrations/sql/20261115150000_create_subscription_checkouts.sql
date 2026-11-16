-- +goose Up
CREATE TABLE IF NOT EXISTS subscription_checkouts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    plan_id UUID NOT NULL REFERENCES subscription_plans(id),
    reference VARCHAR(100) NOT NULL UNIQUE,
    provider VARCHAR(20) NOT NULL,
    amount_minor BIGINT NOT NULL,
    currency VARCHAR(3) NOT NULL,
    country_code VARCHAR(2) NOT NULL DEFAULT '',
    base_price_minor BIGINT NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    authorization_url TEXT NOT NULL DEFAULT '',
    subscription_id UUID REFERENCES business_subscriptions(id) ON DELETE SET NULL,
    paid_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subscription_checkouts_business_status
    ON subscription_checkouts (business_id, status, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS subscription_checkouts;
