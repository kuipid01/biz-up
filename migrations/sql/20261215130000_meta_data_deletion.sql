-- +goose Up

-- Meta data deletion callback support. The encrypted meta_user_id credential
-- binds a Facebook app-scoped user ID to a WhatsApp connection, and the
-- deletion requests table records each verified callback with a hashed
-- provider user ID (never the raw ID or the raw signed request).

ALTER TABLE channel_credentials DROP CONSTRAINT IF EXISTS channel_credentials_type;
ALTER TABLE channel_credentials ADD CONSTRAINT channel_credentials_type
    CHECK (credential_type IN ('access_token', 'webhook_secret', 'api_key', 'meta_user_id'));

CREATE TABLE meta_data_deletion_requests (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider_user_hash char(64) NOT NULL,
    confirmation_code varchar(64) NOT NULL UNIQUE,
    status            varchar(32) NOT NULL DEFAULT 'received',
    connections_found integer NOT NULL DEFAULT 0,
    connections_deleted integer NOT NULL DEFAULT 0,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT meta_data_deletion_requests_status
        CHECK (status IN ('received', 'processing', 'completed', 'matched_none', 'failed'))
);

CREATE INDEX idx_meta_data_deletion_requests_provider_user_hash
    ON meta_data_deletion_requests (provider_user_hash);
CREATE INDEX idx_meta_data_deletion_requests_status
    ON meta_data_deletion_requests (status);

-- +goose Down

DROP TABLE IF EXISTS meta_data_deletion_requests;

ALTER TABLE channel_credentials DROP CONSTRAINT IF EXISTS channel_credentials_type;
ALTER TABLE channel_credentials ADD CONSTRAINT channel_credentials_type
    CHECK (credential_type IN ('access_token', 'webhook_secret', 'api_key'));
