-- +goose Up

-- Money is always integer minor units. Provider rates are integer nanos in the
-- provider's own currency, so no floating point value ever reaches a ledger.
ALTER TABLE business_wallets
    ADD COLUMN IF NOT EXISTS reserved_minor BIGINT NOT NULL DEFAULT 0 CHECK (reserved_minor >= 0);
ALTER TABLE business_wallets
    ADD COLUMN IF NOT EXISTS auto_top_up_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE business_wallets
    ADD COLUMN IF NOT EXISTS auto_top_up_threshold_minor BIGINT NOT NULL DEFAULT 0 CHECK (auto_top_up_threshold_minor >= 0);
ALTER TABLE business_wallets
    ADD COLUMN IF NOT EXISTS auto_top_up_amount_minor BIGINT NOT NULL DEFAULT 0 CHECK (auto_top_up_amount_minor >= 0);
ALTER TABLE business_wallets
    ADD COLUMN IF NOT EXISTS auto_top_up_monthly_limit_minor BIGINT NOT NULL DEFAULT 0 CHECK (auto_top_up_monthly_limit_minor >= 0);
ALTER TABLE business_wallets
    ADD COLUMN IF NOT EXISTS auto_top_up_month_spent_minor BIGINT NOT NULL DEFAULT 0 CHECK (auto_top_up_month_spent_minor >= 0);

CREATE TABLE IF NOT EXISTS platform_admins (
    user_id    UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS subscription_plans (
    id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    name             VARCHAR(80)  NOT NULL,
    slug             VARCHAR(80)  NOT NULL UNIQUE,
    description      TEXT         NOT NULL DEFAULT '',
    price_minor      BIGINT       NOT NULL DEFAULT 0 CHECK (price_minor >= 0),
    currency         VARCHAR(3)   NOT NULL DEFAULT 'NGN',
    billing_interval VARCHAR(16)  NOT NULL DEFAULT 'month' CHECK (billing_interval IN ('month', 'year')),
    active           BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS plan_entitlements (
    id                UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    plan_id           UUID         NOT NULL REFERENCES subscription_plans (id) ON DELETE CASCADE,
    entitlement_key   VARCHAR(80)  NOT NULL,
    entitlement_value JSONB        NOT NULL DEFAULT '{}',
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (plan_id, entitlement_key)
);

CREATE TABLE IF NOT EXISTS business_subscriptions (
    id                   UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id          UUID        NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    plan_id              UUID        NOT NULL REFERENCES subscription_plans (id),
    status               VARCHAR(20) NOT NULL DEFAULT 'active'
        CHECK (status IN ('trialing', 'active', 'past_due', 'suspended', 'cancelled', 'expired')),
    billing_interval     VARCHAR(16) NOT NULL DEFAULT 'month' CHECK (billing_interval IN ('month', 'year')),
    current_period_start TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    current_period_end   TIMESTAMPTZ NOT NULL,
    next_billing_date    TIMESTAMPTZ,
    trial_ends_at        TIMESTAMPTZ,
    cancelled_at         TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_business_subscriptions_live
    ON business_subscriptions (business_id)
    WHERE status IN ('trialing', 'active', 'past_due', 'suspended');
CREATE INDEX IF NOT EXISTS idx_business_subscriptions_business
    ON business_subscriptions (business_id, created_at DESC);

CREATE TABLE IF NOT EXISTS service_catalog (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    service_key  VARCHAR(64) NOT NULL UNIQUE,
    service_name VARCHAR(120) NOT NULL,
    category     VARCHAR(40) NOT NULL DEFAULT 'other',
    billing_unit VARCHAR(32) NOT NULL DEFAULT 'unit',
    description  TEXT        NOT NULL DEFAULT '',
    active       BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS fx_rates (
    id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    base_currency   VARCHAR(3)   NOT NULL,
    quote_currency  VARCHAR(3)   NOT NULL DEFAULT 'NGN',
    rate_nanos      BIGINT       NOT NULL CHECK (rate_nanos > 0),
    effective_from  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    effective_until TIMESTAMPTZ,
    source          VARCHAR(120) NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (effective_until IS NULL OR effective_until > effective_from)
);
CREATE INDEX IF NOT EXISTS idx_fx_rates_lookup
    ON fx_rates (base_currency, quote_currency, effective_from DESC);

CREATE TABLE IF NOT EXISTS provider_rate_cards (
    id                  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    provider            VARCHAR(64)  NOT NULL,
    service_key         VARCHAR(64)  NOT NULL REFERENCES service_catalog (service_key),
    model_or_category   VARCHAR(120) NOT NULL DEFAULT '',
    country_code        VARCHAR(2)   NOT NULL DEFAULT '',
    unit                VARCHAR(32)  NOT NULL DEFAULT 'unit',
    currency            VARCHAR(3)   NOT NULL DEFAULT 'NGN',
    input_rate_nanos    BIGINT       NOT NULL DEFAULT 0 CHECK (input_rate_nanos >= 0),
    cached_input_rate_nanos BIGINT   NOT NULL DEFAULT 0 CHECK (cached_input_rate_nanos >= 0),
    output_rate_nanos   BIGINT       NOT NULL DEFAULT 0 CHECK (output_rate_nanos >= 0),
    unit_rate_nanos     BIGINT       NOT NULL DEFAULT 0 CHECK (unit_rate_nanos >= 0),
    effective_from      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    effective_until     TIMESTAMPTZ,
    source_reference    VARCHAR(200) NOT NULL DEFAULT '',
    active              BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CHECK (effective_until IS NULL OR effective_until > effective_from)
);
CREATE INDEX IF NOT EXISTS idx_provider_rate_cards_lookup
    ON provider_rate_cards (service_key, provider, model_or_category, country_code, effective_from DESC);

CREATE TABLE IF NOT EXISTS pricing_rules (
    id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    service_key           VARCHAR(64) NOT NULL REFERENCES service_catalog (service_key),
    provider              VARCHAR(64) NOT NULL DEFAULT '',
    markup_type           VARCHAR(16) NOT NULL DEFAULT 'percentage'
        CHECK (markup_type IN ('percentage', 'fixed', 'hybrid', 'pass_through')),
    markup_bps            INTEGER     NOT NULL DEFAULT 0 CHECK (markup_bps >= 0),
    fixed_fee_minor       BIGINT      NOT NULL DEFAULT 0 CHECK (fixed_fee_minor >= 0),
    minimum_charge_minor  BIGINT      NOT NULL DEFAULT 0 CHECK (minimum_charge_minor >= 0),
    currency              VARCHAR(3)  NOT NULL DEFAULT 'NGN',
    effective_from        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    effective_until       TIMESTAMPTZ,
    active                BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (effective_until IS NULL OR effective_until > effective_from)
);
CREATE INDEX IF NOT EXISTS idx_pricing_rules_lookup
    ON pricing_rules (service_key, provider, effective_from DESC);

CREATE TABLE IF NOT EXISTS credit_accounts (
    id                      UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id             UUID        NOT NULL UNIQUE REFERENCES businesses (id) ON DELETE CASCADE,
    credit_limit_minor      BIGINT      NOT NULL DEFAULT 0 CHECK (credit_limit_minor >= 0),
    outstanding_minor       BIGINT      NOT NULL DEFAULT 0 CHECK (outstanding_minor >= 0),
    available_credit_minor  BIGINT      NOT NULL DEFAULT 0 CHECK (available_credit_minor >= 0),
    status                  VARCHAR(20) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'active', 'suspended', 'rejected', 'closed')),
    billing_cycle           VARCHAR(16) NOT NULL DEFAULT 'monthly',
    payment_terms_days      INTEGER     NOT NULL DEFAULT 14 CHECK (payment_terms_days >= 0),
    approved_by             UUID        REFERENCES users (id) ON DELETE SET NULL,
    approved_at             TIMESTAMPTZ,
    suspended_at            TIMESTAMPTZ,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS credit_transactions (
    id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id    UUID         NOT NULL REFERENCES credit_accounts (id) ON DELETE CASCADE,
    business_id   UUID         NOT NULL,
    kind          VARCHAR(24)  NOT NULL CHECK (kind IN ('usage', 'payment', 'adjustment', 'refund')),
    amount_minor  BIGINT       NOT NULL CHECK (amount_minor > 0),
    reference     VARCHAR(160) NOT NULL UNIQUE,
    description   TEXT         NOT NULL DEFAULT '',
    invoice_id    UUID,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_credit_transactions_business
    ON credit_transactions (business_id, created_at DESC);

CREATE TABLE IF NOT EXISTS wallet_reservations (
    id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id           UUID        NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    usage_reference       VARCHAR(160) NOT NULL,
    reserved_amount_minor BIGINT      NOT NULL CHECK (reserved_amount_minor > 0),
    settled_amount_minor  BIGINT      NOT NULL DEFAULT 0 CHECK (settled_amount_minor >= 0),
    released_amount_minor BIGINT      NOT NULL DEFAULT 0 CHECK (released_amount_minor >= 0),
    status                VARCHAR(24) NOT NULL DEFAULT 'reserved'
        CHECK (status IN ('reserved', 'partially_settled', 'settled', 'released', 'expired')),
    expires_at            TIMESTAMPTZ NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (business_id, usage_reference)
);
CREATE INDEX IF NOT EXISTS idx_wallet_reservations_expiry
    ON wallet_reservations (status, expires_at);

CREATE TABLE IF NOT EXISTS usage_events (
    id                     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id            UUID         NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    service_key            VARCHAR(64)  NOT NULL REFERENCES service_catalog (service_key),
    provider               VARCHAR(64)  NOT NULL DEFAULT '',
    provider_reference     VARCHAR(160) NOT NULL DEFAULT '',
    model                  VARCHAR(120) NOT NULL DEFAULT '',
    quantity               BIGINT       NOT NULL DEFAULT 1 CHECK (quantity >= 0),
    unit                   VARCHAR(32)  NOT NULL DEFAULT 'unit',
    input_tokens           BIGINT       NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens          BIGINT       NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cached_tokens          BIGINT       NOT NULL DEFAULT 0 CHECK (cached_tokens >= 0),
    provider_cost_minor    BIGINT       NOT NULL DEFAULT 0 CHECK (provider_cost_minor >= 0),
    provider_currency      VARCHAR(3)   NOT NULL DEFAULT 'NGN',
    fx_rate_nanos          BIGINT       NOT NULL DEFAULT 1000000000,
    provider_cost_ngn_minor BIGINT      NOT NULL DEFAULT 0 CHECK (provider_cost_ngn_minor >= 0),
    bizup_fee_minor        BIGINT       NOT NULL DEFAULT 0 CHECK (bizup_fee_minor >= 0),
    merchant_charge_minor  BIGINT       NOT NULL DEFAULT 0 CHECK (merchant_charge_minor >= 0),
    pricing_rule_id        UUID         REFERENCES pricing_rules (id) ON DELETE SET NULL,
    rate_card_id           UUID         REFERENCES provider_rate_cards (id) ON DELETE SET NULL,
    pricing_snapshot       JSONB        NOT NULL DEFAULT '{}',
    settlement_method      VARCHAR(16)  NOT NULL DEFAULT 'wallet'
        CHECK (settlement_method IN ('wallet', 'postpaid', 'none')),
    status                 VARCHAR(20)  NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'settled', 'failed', 'reversed')),
    idempotency_key        VARCHAR(160) NOT NULL,
    related_entity_type    VARCHAR(48)  NOT NULL DEFAULT '',
    related_entity_id      VARCHAR(80)  NOT NULL DEFAULT '',
    error_message          TEXT         NOT NULL DEFAULT '',
    occurred_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    settled_at             TIMESTAMPTZ,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (business_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS idx_usage_events_business_date
    ON usage_events (business_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_usage_events_service_date
    ON usage_events (service_key, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_usage_events_status
    ON usage_events (status, occurred_at);

CREATE TABLE IF NOT EXISTS billing_invoices (
    id                     UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id            UUID         NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    invoice_number         VARCHAR(40)  NOT NULL UNIQUE,
    currency               VARCHAR(3)   NOT NULL DEFAULT 'NGN',
    subscription_amount_minor BIGINT    NOT NULL DEFAULT 0 CHECK (subscription_amount_minor >= 0),
    usage_amount_minor     BIGINT       NOT NULL DEFAULT 0 CHECK (usage_amount_minor >= 0),
    adjustments_minor      BIGINT       NOT NULL DEFAULT 0,
    total_minor            BIGINT       NOT NULL DEFAULT 0 CHECK (total_minor >= 0),
    paid_amount_minor      BIGINT       NOT NULL DEFAULT 0 CHECK (paid_amount_minor >= 0),
    outstanding_amount_minor BIGINT     NOT NULL DEFAULT 0 CHECK (outstanding_amount_minor >= 0),
    status                 VARCHAR(20)  NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft', 'issued', 'partially_paid', 'paid', 'overdue', 'void')),
    period_start           TIMESTAMPTZ  NOT NULL,
    period_end             TIMESTAMPTZ  NOT NULL,
    issued_at              TIMESTAMPTZ,
    due_at                 TIMESTAMPTZ,
    paid_at                TIMESTAMPTZ,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_billing_invoices_business
    ON billing_invoices (business_id, created_at DESC);

CREATE TABLE IF NOT EXISTS invoice_items (
    id                         UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id                 UUID         NOT NULL REFERENCES billing_invoices (id) ON DELETE CASCADE,
    item_type                  VARCHAR(32)  NOT NULL DEFAULT 'usage',
    description                TEXT         NOT NULL,
    quantity                   BIGINT       NOT NULL DEFAULT 1,
    unit_price_minor           BIGINT       NOT NULL DEFAULT 0,
    total_minor                BIGINT       NOT NULL DEFAULT 0,
    provider_cost_minor        BIGINT       NOT NULL DEFAULT 0,
    related_usage_event_id     UUID         REFERENCES usage_events (id) ON DELETE SET NULL,
    related_subscription_id    UUID         REFERENCES business_subscriptions (id) ON DELETE SET NULL,
    metadata                   JSONB        NOT NULL DEFAULT '{}',
    created_at                 TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_invoice_items_invoice ON invoice_items (invoice_id);

CREATE TABLE IF NOT EXISTS billing_audit_logs (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_user_id UUID        REFERENCES users (id) ON DELETE SET NULL,
    business_id   UUID        REFERENCES businesses (id) ON DELETE SET NULL,
    action        VARCHAR(80) NOT NULL,
    entity_type   VARCHAR(60) NOT NULL,
    entity_id     VARCHAR(80) NOT NULL DEFAULT '',
    before        JSONB       NOT NULL DEFAULT '{}',
    after         JSONB       NOT NULL DEFAULT '{}',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_billing_audit_logs_created
    ON billing_audit_logs (created_at DESC);

-- Initial configurable catalogue. These values are editable by platform admins.
INSERT INTO subscription_plans (name, slug, description, price_minor, currency)
VALUES
    ('Starter', 'starter', 'For a small team getting organised on WhatsApp.', 350000, 'NGN'),
    ('Growth', 'growth', 'For growing businesses with a team inbox and automations.', 950000, 'NGN'),
    ('Business', 'business', 'For established operations that need advanced controls.', 2000000, 'NGN')
ON CONFLICT (slug) DO NOTHING;

INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'staff_seats', '{"limit": 2}'::jsonb FROM subscription_plans WHERE slug = 'starter'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'whatsapp_connections', '{"limit": 1}'::jsonb FROM subscription_plans WHERE slug = 'starter'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'advanced_analytics', '{"enabled": false}'::jsonb FROM subscription_plans WHERE slug = 'starter'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'team_inbox', '{"enabled": true}'::jsonb FROM subscription_plans WHERE slug = 'starter'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;

INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'staff_seats', '{"limit": 10}'::jsonb FROM subscription_plans WHERE slug = 'growth'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'whatsapp_connections', '{"limit": 2}'::jsonb FROM subscription_plans WHERE slug = 'growth'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'advanced_analytics', '{"enabled": true}'::jsonb FROM subscription_plans WHERE slug = 'growth'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'advanced_workflow_builder', '{"enabled": true}'::jsonb FROM subscription_plans WHERE slug = 'growth'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;

INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'staff_seats', '{"limit": 50}'::jsonb FROM subscription_plans WHERE slug = 'business'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'whatsapp_connections', '{"limit": 10}'::jsonb FROM subscription_plans WHERE slug = 'business'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'advanced_analytics', '{"enabled": true}'::jsonb FROM subscription_plans WHERE slug = 'business'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'advanced_workflow_builder', '{"enabled": true}'::jsonb FROM subscription_plans WHERE slug = 'business'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;
INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'priority_support', '{"enabled": true}'::jsonb FROM subscription_plans WHERE slug = 'business'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;

INSERT INTO service_catalog (service_key, service_name, category, billing_unit, description)
VALUES
    ('ai_text', 'AI text generation', 'ai', 'request', 'Text generation priced from actual provider token usage.'),
    ('ai_image', 'AI image generation', 'ai', 'image', 'Image generation priced from the provider image charge.'),
    ('whatsapp_marketing', 'WhatsApp marketing message', 'whatsapp', 'message', 'Marketing template delivered by the provider.'),
    ('whatsapp_utility', 'WhatsApp utility message', 'whatsapp', 'message', 'Utility template delivered by the provider.'),
    ('whatsapp_authentication', 'WhatsApp authentication message', 'whatsapp', 'message', 'Authentication template delivered by the provider.'),
    ('whatsapp_service', 'WhatsApp service message', 'whatsapp', 'message', 'Service reply, subject to provider free-tier rules.'),
    ('email_delivery', 'Email delivery', 'email', 'email', 'A successfully delivered transactional or marketing email.'),
    ('workflow_execution', 'Workflow execution', 'workflow', 'execution', 'One completed merchant-configured workflow execution.'),
    ('shipping_booking', 'Shipping booking', 'shipping', 'shipment', 'A confirmed carrier booking.')
ON CONFLICT (service_key) DO NOTHING;

INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor)
SELECT 'ai_text', '', 'percentage', 4000, 0, 0
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'ai_text' AND active);
INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor)
SELECT 'ai_image', '', 'percentage', 4000, 0, 0
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'ai_image' AND active);
INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor)
SELECT service_key, '', 'percentage', 500, 0, 0
FROM (VALUES ('whatsapp_marketing'), ('whatsapp_utility'), ('whatsapp_authentication'), ('whatsapp_service')) AS v(service_key)
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules p WHERE p.service_key = v.service_key AND p.active);
INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor)
SELECT 'email_delivery', '', 'percentage', 2000, 0, 0
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'email_delivery' AND active);
INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor)
SELECT 'workflow_execution', '', 'fixed', 0, 300, 300
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'workflow_execution' AND active);
INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor)
SELECT 'shipping_booking', '', 'percentage', 400, 0, 0
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'shipping_booking' AND active);

INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'NGN', 'NGN', 1000000000, 'identity'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'NGN' AND quote_currency = 'NGN');

-- +goose Down

DROP TABLE IF EXISTS billing_audit_logs;
DROP TABLE IF EXISTS invoice_items;
DROP TABLE IF EXISTS billing_invoices;
DROP TABLE IF EXISTS usage_events;
DROP TABLE IF EXISTS wallet_reservations;
DROP TABLE IF EXISTS credit_transactions;
DROP TABLE IF EXISTS credit_accounts;
DROP TABLE IF EXISTS pricing_rules;
DROP TABLE IF EXISTS provider_rate_cards;
DROP TABLE IF EXISTS fx_rates;
DROP TABLE IF EXISTS service_catalog;
DROP TABLE IF EXISTS business_subscriptions;
DROP TABLE IF EXISTS plan_entitlements;
DROP TABLE IF EXISTS subscription_plans;
DROP TABLE IF EXISTS platform_admins;

ALTER TABLE business_wallets
    DROP COLUMN IF EXISTS auto_top_up_month_spent_minor,
    DROP COLUMN IF EXISTS auto_top_up_monthly_limit_minor,
    DROP COLUMN IF EXISTS auto_top_up_amount_minor,
    DROP COLUMN IF EXISTS auto_top_up_threshold_minor,
    DROP COLUMN IF EXISTS auto_top_up_enabled,
    DROP COLUMN IF EXISTS reserved_minor;
