-- +goose Up

CREATE TABLE IF NOT EXISTS email_templates (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id       UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    name              VARCHAR(160) NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    category          VARCHAR(40) NOT NULL DEFAULT 'general',
    email_type        VARCHAR(40) NOT NULL DEFAULT 'order_confirmation',
    status            VARCHAR(16) NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft', 'published', 'archived')),
    blocks            JSONB NOT NULL DEFAULT '[]',
    schema_version    INTEGER NOT NULL DEFAULT 1,
    published_version INTEGER,
    is_default_for    VARCHAR(40),
    source_html       TEXT NOT NULL DEFAULT '',
    library_key       VARCHAR(80),
    forked_from_id    UUID REFERENCES email_templates (id) ON DELETE SET NULL,
    created_by        UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at        TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_email_templates_default
    ON email_templates (business_id, is_default_for)
    WHERE is_default_for IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_email_templates_business
    ON email_templates (business_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS email_template_versions (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    template_id   UUID NOT NULL REFERENCES email_templates (id) ON DELETE CASCADE,
    business_id   UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    version       INTEGER NOT NULL,
    blocks        JSONB NOT NULL DEFAULT '[]',
    compiled_html TEXT NOT NULL DEFAULT '',
    variables     JSONB NOT NULL DEFAULT '[]',
    schema_version INTEGER NOT NULL DEFAULT 1,
    created_by    UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (template_id, version)
);

CREATE TABLE IF NOT EXISTS email_template_purchases (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id   UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    library_key   VARCHAR(80) NOT NULL,
    purchased_by  UUID REFERENCES users (id) ON DELETE SET NULL,
    price_minor   BIGINT NOT NULL DEFAULT 0,
    currency      VARCHAR(3) NOT NULL DEFAULT 'NGN',
    usage_event_id UUID,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (business_id, library_key)
);

CREATE TABLE IF NOT EXISTS business_email_settings (
    business_id    UUID PRIMARY KEY REFERENCES businesses (id) ON DELETE CASCADE,
    from_name      VARCHAR(120) NOT NULL DEFAULT '',
    from_email     VARCHAR(255) NOT NULL DEFAULT '',
    reply_to       VARCHAR(255) NOT NULL DEFAULT '',
    logo_url       TEXT NOT NULL DEFAULT '',
    primary_color  VARCHAR(9) NOT NULL DEFAULT '#0B7A3B',
    accent_color   VARCHAR(9) NOT NULL DEFAULT '#0B7A3B',
    font_family    VARCHAR(40) NOT NULL DEFAULT 'sans',
    footer_address TEXT NOT NULL DEFAULT '',
    social_links   JSONB NOT NULL DEFAULT '{}',
    sender_verified BOOLEAN NOT NULL DEFAULT FALSE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS email_automations (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id  UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    event_key    VARCHAR(40) NOT NULL,
    enabled      BOOLEAN NOT NULL DEFAULT FALSE,
    template_id  UUID REFERENCES email_templates (id) ON DELETE SET NULL,
    subject      VARCHAR(200) NOT NULL DEFAULT '',
    delay_seconds INTEGER NOT NULL DEFAULT 0 CHECK (delay_seconds >= 0),
    conditions   JSONB NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (business_id, event_key)
);
CREATE INDEX IF NOT EXISTS idx_email_automations_business
    ON email_automations (business_id);

CREATE TABLE IF NOT EXISTS email_sends (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id        UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    automation_id      UUID REFERENCES email_automations (id) ON DELETE SET NULL,
    template_id        UUID REFERENCES email_templates (id) ON DELETE SET NULL,
    template_version   INTEGER NOT NULL DEFAULT 0,
    event_key          VARCHAR(40) NOT NULL DEFAULT '',
    entity_id          VARCHAR(80) NOT NULL DEFAULT '',
    category           VARCHAR(16) NOT NULL DEFAULT 'transactional',
    recipient          VARCHAR(255) NOT NULL DEFAULT '',
    subject            VARCHAR(255) NOT NULL DEFAULT '',
    status             VARCHAR(24) NOT NULL DEFAULT 'queued',
    provider           VARCHAR(20) NOT NULL DEFAULT 'brevo',
    provider_message_id VARCHAR(255) NOT NULL DEFAULT '',
    idempotency_key    VARCHAR(200) NOT NULL,
    html               TEXT NOT NULL DEFAULT '',
    variables          JSONB NOT NULL DEFAULT '{}',
    error              TEXT NOT NULL DEFAULT '',
    dry_run            BOOLEAN NOT NULL DEFAULT FALSE,
    queued_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    accepted_at        TIMESTAMPTZ,
    delivered_at       TIMESTAMPTZ,
    failed_at          TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (idempotency_key)
);
CREATE INDEX IF NOT EXISTS idx_email_sends_business
    ON email_sends (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_email_sends_business_status
    ON email_sends (business_id, status);

CREATE TABLE IF NOT EXISTS email_provider_events (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    send_id           UUID REFERENCES email_sends (id) ON DELETE CASCADE,
    business_id       UUID,
    provider          VARCHAR(20) NOT NULL,
    provider_event_id VARCHAR(180) NOT NULL,
    event_type        VARCHAR(40) NOT NULL,
    payload           JSONB NOT NULL DEFAULT '{}',
    received_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (provider, provider_event_id)
);

INSERT INTO service_catalog (service_key, service_name, category, billing_unit, description)
VALUES ('email_template', 'Premium email template', 'email', 'template',
        'One-time purchase of a premium email template.')
ON CONFLICT (service_key) DO NOTHING;

INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor, active)
SELECT 'email_template', '', 'fixed', 0, 20000, 20000, TRUE
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'email_template' AND active);

-- Email was priced as a percentage of a provider cost we never passed, which
-- made every send free. Replace it with the configured per-email fee.
UPDATE pricing_rules
SET active = FALSE, effective_until = NOW(), updated_at = NOW()
WHERE service_key = 'email_delivery' AND active;

INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor, active)
SELECT 'email_delivery', '', 'fixed', 0, 200, 200, TRUE
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'email_delivery' AND active);

-- +goose Down

DELETE FROM pricing_rules WHERE service_key = 'email_template';
DELETE FROM service_catalog WHERE service_key = 'email_template';

DROP TABLE IF EXISTS email_provider_events;
DROP TABLE IF EXISTS email_sends;
DROP TABLE IF EXISTS email_automations;
DROP TABLE IF EXISTS business_email_settings;
DROP TABLE IF EXISTS email_template_purchases;
DROP TABLE IF EXISTS email_template_versions;
DROP TABLE IF EXISTS email_templates;

INSERT INTO pricing_rules (service_key, provider, markup_type, markup_bps, fixed_fee_minor, minimum_charge_minor, active)
SELECT 'email_delivery', '', 'percentage', 2000, 0, 0, TRUE
WHERE NOT EXISTS (SELECT 1 FROM pricing_rules WHERE service_key = 'email_delivery' AND active);
