-- +goose Up
CREATE TABLE channel_connections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    channel_type varchar(32) NOT NULL,
    provider varchar(64) NOT NULL,
    phone_number varchar(32) NOT NULL,
    phone_number_id varchar(128) NOT NULL DEFAULT '',
    business_account_id varchar(128) NOT NULL DEFAULT '',
    webhook_url text NOT NULL DEFAULT '',
    display_name varchar(200) NOT NULL DEFAULT '',
    metadata jsonb NOT NULL DEFAULT '{}',
    status varchar(20) NOT NULL DEFAULT 'pending',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CONSTRAINT channel_connections_channel_type CHECK (channel_type IN ('whatsapp', 'telegram')),
    CONSTRAINT channel_connections_status CHECK (status IN ('pending', 'connected', 'disabled', 'failed'))
);

CREATE INDEX idx_channel_connections_business_id ON channel_connections (business_id);
CREATE INDEX idx_channel_connections_status ON channel_connections (status);
CREATE INDEX idx_channel_connections_provider ON channel_connections (provider);
CREATE INDEX idx_channel_connections_deleted_at ON channel_connections (deleted_at);

CREATE TABLE channel_credentials (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id uuid NOT NULL REFERENCES channel_connections (id) ON UPDATE CASCADE ON DELETE CASCADE,
    credential_type varchar(32) NOT NULL,
    value_encrypted text NOT NULL,
    last4 varchar(8) NOT NULL DEFAULT '',
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT channel_credentials_type CHECK (credential_type IN ('access_token', 'webhook_secret', 'api_key'))
);

CREATE INDEX idx_channel_credentials_connection_id ON channel_credentials (connection_id);
CREATE INDEX idx_channel_credentials_type ON channel_credentials (credential_type);

CREATE TABLE channel_webhook_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id uuid NOT NULL REFERENCES channel_connections (id) ON UPDATE CASCADE ON DELETE CASCADE,
    provider varchar(64) NOT NULL,
    provider_event_type varchar(64) NOT NULL,
    provider_message_id varchar(128) NOT NULL,
    signature_valid boolean NOT NULL DEFAULT true,
    status varchar(32) NOT NULL DEFAULT 'queued',
    raw_payload jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT channel_webhook_events_status CHECK (status IN ('queued', 'processed', 'failed'))
);

CREATE INDEX idx_channel_webhook_events_connection_id ON channel_webhook_events (connection_id);
CREATE INDEX idx_channel_webhook_events_provider_message_id ON channel_webhook_events (connection_id, provider_message_id);
CREATE INDEX idx_channel_webhook_events_status ON channel_webhook_events (status);

CREATE TABLE channel_message_deliveries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id uuid NOT NULL REFERENCES channel_connections (id) ON UPDATE CASCADE ON DELETE CASCADE,
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    direction varchar(16) NOT NULL,
    recipient varchar(64) NOT NULL,
    text text NOT NULL DEFAULT '',
    media_type varchar(32) NOT NULL DEFAULT '',
    media_url text NOT NULL DEFAULT '',
    caption text NOT NULL DEFAULT '',
    provider_message_id varchar(128) NOT NULL,
    status varchar(20) NOT NULL DEFAULT 'queued',
    last_error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT channel_message_deliveries_direction CHECK (direction IN ('inbound', 'outbound')),
    CONSTRAINT channel_message_deliveries_status CHECK (status IN ('queued', 'sent', 'delivered', 'read', 'failed'))
);

CREATE INDEX idx_channel_message_deliveries_connection_id ON channel_message_deliveries (connection_id);
CREATE INDEX idx_channel_message_deliveries_business_id ON channel_message_deliveries (business_id);
CREATE INDEX idx_channel_message_deliveries_status ON channel_message_deliveries (status);
CREATE INDEX idx_channel_message_deliveries_provider_message_id ON channel_message_deliveries (provider_message_id);

-- +goose Down
DROP TABLE channel_message_deliveries;
DROP TABLE channel_webhook_events;
DROP TABLE channel_credentials;
DROP TABLE channel_connections;
