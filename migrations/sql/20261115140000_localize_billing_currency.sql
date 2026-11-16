-- +goose Up

-- Launch billing only in the English-speaking African markets and the USD
-- fallback used when a visitor's country cannot be determined.
UPDATE country_pricing_profiles
SET active = FALSE, updated_at = NOW()
WHERE country_code NOT IN ('NG', 'GH', 'KE', 'ZA', 'TZ', 'UG', 'RW', 'ZM', 'BW', 'MU', 'US');

ALTER TABLE business_subscriptions
    ADD COLUMN IF NOT EXISTS price_minor BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS currency VARCHAR(3) NOT NULL DEFAULT 'NGN',
    ADD COLUMN IF NOT EXISTS country_code VARCHAR(2) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS base_price_minor BIGINT NOT NULL DEFAULT 0;

UPDATE business_subscriptions AS sub
SET price_minor = COALESCE(plan.price_minor, 0),
    currency = COALESCE(plan.currency, 'NGN'),
    base_price_minor = COALESCE(plan.price_minor, 0),
    country_code = COALESCE(b.country, '')
FROM subscription_plans AS plan, businesses AS b
WHERE plan.id = sub.plan_id
  AND b.id = sub.business_id
  AND sub.price_minor = 0;

ALTER TABLE usage_events
    ADD COLUMN IF NOT EXISTS settlement_currency VARCHAR(3) NOT NULL DEFAULT 'NGN',
    ADD COLUMN IF NOT EXISTS settlement_amount_minor BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS settlement_provider_cost_minor BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS settlement_bizup_fee_minor BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS settlement_fx_rate_nanos BIGINT NOT NULL DEFAULT 1000000000;

UPDATE usage_events
SET settlement_currency = 'NGN',
    settlement_amount_minor = merchant_charge_minor,
    settlement_provider_cost_minor = provider_cost_ngn_minor,
    settlement_bizup_fee_minor = bizup_fee_minor,
    settlement_fx_rate_nanos = 1000000000
WHERE settlement_amount_minor = 0;

-- Only empty wallets are re-denominated automatically. Non-zero NGN balances
-- keep their existing currency so historical money is never reinterpreted.
UPDATE business_wallets AS w
SET currency = b.currency, updated_at = NOW()
FROM businesses AS b
WHERE b.id = w.business_id
  AND w.balance_minor = 0
  AND w.reserved_minor = 0
  AND b.currency <> ''
  AND w.currency <> b.currency;

-- +goose Down

UPDATE business_wallets AS w
SET currency = 'NGN', updated_at = NOW()
FROM businesses AS b
WHERE b.id = w.business_id
  AND b.currency <> 'NGN'
  AND w.balance_minor = 0
  AND w.reserved_minor = 0;

ALTER TABLE usage_events
    DROP COLUMN IF EXISTS settlement_currency,
    DROP COLUMN IF EXISTS settlement_amount_minor,
    DROP COLUMN IF EXISTS settlement_provider_cost_minor,
    DROP COLUMN IF EXISTS settlement_bizup_fee_minor,
    DROP COLUMN IF EXISTS settlement_fx_rate_nanos;

ALTER TABLE business_subscriptions
    DROP COLUMN IF EXISTS price_minor,
    DROP COLUMN IF EXISTS currency,
    DROP COLUMN IF EXISTS country_code,
    DROP COLUMN IF EXISTS base_price_minor;

UPDATE country_pricing_profiles SET active = TRUE, updated_at = NOW();
