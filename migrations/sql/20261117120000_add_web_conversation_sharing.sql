-- +goose Up
-- Rich web-chat messages, secure customer access, and read/presence tracking.

ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS customer_last_read_at timestamptz,
    ADD COLUMN IF NOT EXISTS merchant_last_read_at timestamptz;

ALTER TABLE conversation_messages
    ADD COLUMN IF NOT EXISTS message_type varchar(32) NOT NULL DEFAULT 'TEXT',
    ADD COLUMN IF NOT EXISTS metadata jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS client_id varchar(128) NOT NULL DEFAULT '';

ALTER TABLE conversation_messages
    DROP CONSTRAINT IF EXISTS conversation_messages_sender_role;
ALTER TABLE conversation_messages
    ADD CONSTRAINT conversation_messages_sender_role
    CHECK (sender_role IN ('customer', 'assistant', 'you', 'system'));

CREATE UNIQUE INDEX IF NOT EXISTS idx_conversation_messages_client_id
    ON conversation_messages (conversation_id, client_id)
    WHERE client_id <> '';

CREATE TABLE IF NOT EXISTS conversation_attachments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    conversation_id uuid NOT NULL REFERENCES conversations (id) ON UPDATE CASCADE ON DELETE CASCADE,
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    message_id uuid REFERENCES conversation_messages (id) ON UPDATE CASCADE ON DELETE CASCADE,
    url text NOT NULL,
    storage_key text NOT NULL DEFAULT '',
    mime_type varchar(150) NOT NULL DEFAULT '',
    file_size bigint NOT NULL DEFAULT 0,
    uploaded_by_role varchar(32) NOT NULL DEFAULT 'you',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_conversation_attachments_message
    ON conversation_attachments (message_id);
CREATE INDEX IF NOT EXISTS idx_conversation_attachments_conversation
    ON conversation_attachments (conversation_id, created_at DESC);

CREATE TABLE IF NOT EXISTS conversation_access_grants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    conversation_id uuid NOT NULL REFERENCES conversations (id) ON UPDATE CASCADE ON DELETE CASCADE,
    token_hash char(64) NOT NULL UNIQUE,
    verification_hash char(64) NOT NULL DEFAULT '',
    allow_replies boolean NOT NULL DEFAULT true,
    allow_uploads boolean NOT NULL DEFAULT true,
    require_verification boolean NOT NULL DEFAULT false,
    created_by_user_id uuid REFERENCES users (id) ON UPDATE CASCADE ON DELETE SET NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_conversation_access_grants_conversation
    ON conversation_access_grants (conversation_id, created_at DESC);

CREATE TABLE IF NOT EXISTS conversation_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    access_grant_id uuid NOT NULL REFERENCES conversation_access_grants (id) ON UPDATE CASCADE ON DELETE CASCADE,
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    conversation_id uuid NOT NULL REFERENCES conversations (id) ON UPDATE CASCADE ON DELETE CASCADE,
    token_hash char(64) NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_conversation_sessions_conversation
    ON conversation_sessions (conversation_id, expires_at DESC);
CREATE INDEX IF NOT EXISTS idx_conversation_sessions_grant
    ON conversation_sessions (access_grant_id);

CREATE TABLE IF NOT EXISTS conversation_audit_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    conversation_id uuid NOT NULL REFERENCES conversations (id) ON UPDATE CASCADE ON DELETE CASCADE,
    actor_type varchar(32) NOT NULL,
    actor_id varchar(128) NOT NULL DEFAULT '',
    action varchar(64) NOT NULL,
    metadata jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_conversation_audit_events_conversation
    ON conversation_audit_events (conversation_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS conversation_audit_events;
DROP TABLE IF EXISTS conversation_sessions;
DROP TABLE IF EXISTS conversation_access_grants;
DROP TABLE IF EXISTS conversation_attachments;
DROP INDEX IF EXISTS idx_conversation_messages_client_id;
ALTER TABLE conversation_messages
    DROP COLUMN IF EXISTS client_id,
    DROP COLUMN IF EXISTS metadata,
    DROP COLUMN IF EXISTS message_type;
ALTER TABLE conversations
    DROP COLUMN IF EXISTS merchant_last_read_at,
    DROP COLUMN IF EXISTS customer_last_read_at;