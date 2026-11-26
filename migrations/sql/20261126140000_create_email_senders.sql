-- +goose Up

-- One address a merchant may send from. Platform-domain addresses are unique
-- across the whole table so two stores cannot claim the same inbox face.
CREATE TABLE IF NOT EXISTS email_sender_addresses (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id        UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    name               VARCHAR(120) NOT NULL DEFAULT '',
    email              VARCHAR(255) NOT NULL,
    domain             VARCHAR(255) NOT NULL,
    provider           VARCHAR(20) NOT NULL DEFAULT 'brevo',
    provider_sender_id VARCHAR(64) NOT NULL DEFAULT '',
    status             VARCHAR(16) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'verified', 'failed')),
    is_default         BOOLEAN NOT NULL DEFAULT FALSE,
    created_by         UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at         TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_email_sender_addresses_email
    ON email_sender_addresses (LOWER(email))
    WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_email_sender_addresses_provider
    ON email_sender_addresses (provider, provider_sender_id)
    WHERE deleted_at IS NULL AND provider_sender_id <> '';
CREATE UNIQUE INDEX IF NOT EXISTS uq_email_sender_addresses_default
    ON email_sender_addresses (business_id)
    WHERE is_default AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_email_sender_addresses_business
    ON email_sender_addresses (business_id, created_at);

-- A merchant-owned domain being authenticated with the provider. The DNS
-- records are stored as returned so the settings page can show them again
-- without asking the provider every time.
CREATE TABLE IF NOT EXISTS email_sender_domains (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id     UUID NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    domain          VARCHAR(255) NOT NULL,
    provider        VARCHAR(20) NOT NULL DEFAULT 'brevo',
    status          VARCHAR(16) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'authenticated', 'failed')),
    dns_records     JSONB NOT NULL DEFAULT '[]',
    last_checked_at TIMESTAMPTZ,
    created_by      UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at      TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_email_sender_domains_domain
    ON email_sender_domains (LOWER(domain))
    WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_email_sender_domains_business
    ON email_sender_domains (business_id, created_at);

-- +goose Down

DROP TABLE IF EXISTS email_sender_domains;
DROP TABLE IF EXISTS email_sender_addresses;
