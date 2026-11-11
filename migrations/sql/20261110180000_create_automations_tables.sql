-- +goose Up

-- ─── Shipping ────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS shipping_zones (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID        NOT NULL,
    name        VARCHAR(120) NOT NULL,
    countries   JSONB        NOT NULL DEFAULT '[]',
    regions     JSONB        NOT NULL DEFAULT '[]',
    is_default  BOOLEAN      NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_shipping_zones_business ON shipping_zones (business_id);

CREATE TABLE IF NOT EXISTS shipping_rates (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    zone_id          UUID        NOT NULL REFERENCES shipping_zones (id) ON DELETE CASCADE,
    business_id      UUID        NOT NULL,
    name             VARCHAR(120) NOT NULL,
    min_weight_grams BIGINT      NOT NULL DEFAULT 0,
    max_weight_grams BIGINT      NOT NULL DEFAULT 0,
    min_order_minor  BIGINT      NOT NULL DEFAULT 0,
    free_above_minor BIGINT      NOT NULL DEFAULT 0,
    rate_minor       BIGINT      NOT NULL DEFAULT 0,
    is_active        BOOLEAN     NOT NULL DEFAULT TRUE,
    estimated_days   VARCHAR(40),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_shipping_rates_zone     ON shipping_rates (zone_id);
CREATE INDEX IF NOT EXISTS idx_shipping_rates_business ON shipping_rates (business_id);

-- ─── Payment Config ──────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS payment_configs (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id             UUID        NOT NULL UNIQUE,
    enabled_methods         JSONB       NOT NULL DEFAULT '[]',
    bank_details            JSONB       NOT NULL DEFAULT '{}',
    pay_connect_api_key     TEXT        NOT NULL DEFAULT '',
    pay_connect_key_last4   VARCHAR(4)  NOT NULL DEFAULT '',
    pay_connect_base_url    VARCHAR(255) NOT NULL DEFAULT '',
    pay_connect_connected   BOOLEAN     NOT NULL DEFAULT FALSE,
    cod_enabled             BOOLEAN     NOT NULL DEFAULT FALSE,
    cod_rules               JSONB       NOT NULL DEFAULT '{}',
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ─── Automation Rules ────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS automation_rules (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id      UUID         NOT NULL,
    name             VARCHAR(180) NOT NULL,
    description      TEXT         NOT NULL DEFAULT '',
    trigger_type     VARCHAR(60)  NOT NULL,
    trigger_config   JSONB        NOT NULL DEFAULT '{}',
    condition_config JSONB        NOT NULL DEFAULT '{}',
    actions          JSONB        NOT NULL DEFAULT '[]',
    is_active        BOOLEAN      NOT NULL DEFAULT TRUE,
    run_count        BIGINT       NOT NULL DEFAULT 0,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_automation_rules_business ON automation_rules (business_id);

CREATE TABLE IF NOT EXISTS automation_logs (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    rule_id      UUID        REFERENCES automation_rules (id) ON DELETE SET NULL,
    business_id  UUID        NOT NULL,
    trigger_data JSONB       NOT NULL DEFAULT '{}',
    result       JSONB       NOT NULL DEFAULT '{}',
    status       VARCHAR(20) NOT NULL DEFAULT 'success',
    error_message TEXT       NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_automation_logs_business ON automation_logs (business_id);
CREATE INDEX IF NOT EXISTS idx_automation_logs_rule     ON automation_logs (rule_id);

-- +goose Down

DROP TABLE IF EXISTS automation_logs;
DROP TABLE IF EXISTS automation_rules;
DROP TABLE IF EXISTS payment_configs;
DROP TABLE IF EXISTS shipping_rates;
DROP TABLE IF EXISTS shipping_zones;

