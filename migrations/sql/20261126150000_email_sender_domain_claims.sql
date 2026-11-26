-- +goose Up

-- A domain claim is provisional until its DNS records verify. The old global
-- unique index let the first business to type any domain hold it forever, even
-- though only the domain's real owner can publish its DNS records. Now a
-- business may only hold one claim per domain, and only one business may hold
-- the authenticated (verified) claim.
DROP INDEX IF EXISTS uq_email_sender_domains_domain;

CREATE UNIQUE INDEX IF NOT EXISTS uq_email_sender_domains_business_domain
    ON email_sender_domains (business_id, LOWER(domain))
    WHERE deleted_at IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uq_email_sender_domains_authenticated
    ON email_sender_domains (LOWER(domain))
    WHERE status = 'authenticated' AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_email_sender_domains_domain
    ON email_sender_domains (LOWER(domain))
    WHERE deleted_at IS NULL;

-- +goose Down

DROP INDEX IF EXISTS idx_email_sender_domains_domain;
DROP INDEX IF EXISTS uq_email_sender_domains_authenticated;
DROP INDEX IF EXISTS uq_email_sender_domains_business_domain;

CREATE UNIQUE INDEX IF NOT EXISTS uq_email_sender_domains_domain
    ON email_sender_domains (LOWER(domain))
    WHERE deleted_at IS NULL;
