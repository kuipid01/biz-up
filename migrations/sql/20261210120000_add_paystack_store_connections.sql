-- +goose Up

-- One Paystack account per business. Store checkout charges go to this account,
-- so the key belongs to the merchant, not to the platform.
CREATE TABLE IF NOT EXISTS paystack_connections (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID         NOT NULL UNIQUE,
    secret_key  TEXT         NOT NULL DEFAULT '',
    public_key  VARCHAR(255) NOT NULL DEFAULT '',
    key_last4   VARCHAR(4)   NOT NULL DEFAULT '',
    currency    VARCHAR(3)   NOT NULL DEFAULT '',
    connected   BOOLEAN      NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- +goose Down

DROP TABLE IF EXISTS paystack_connections;
