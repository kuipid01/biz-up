-- +goose Up
CREATE TABLE IF NOT EXISTS conversations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    customer_id uuid REFERENCES customers (id) ON UPDATE CASCADE ON DELETE SET NULL,
    channel varchar(32) NOT NULL DEFAULT 'whatsapp',
    channel_connection_id uuid REFERENCES channel_connections (id) ON UPDATE CASCADE ON DELETE SET NULL,
    status varchar(32) NOT NULL DEFAULT 'assistant',
    handover_reason text NOT NULL DEFAULT '',
    last_message_text text NOT NULL DEFAULT '',
    last_message_at timestamptz NOT NULL DEFAULT now(),
    unread_count integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT conversations_status_check CHECK (status IN ('needs_human', 'assistant', 'you', 'closed'))
);

CREATE INDEX IF NOT EXISTS idx_conversations_business_id ON conversations (business_id);
CREATE INDEX IF NOT EXISTS idx_conversations_customer_id ON conversations (customer_id);
CREATE INDEX IF NOT EXISTS idx_conversations_status ON conversations (business_id, status);
CREATE INDEX IF NOT EXISTS idx_conversations_last_message_at ON conversations (business_id, last_message_at DESC);

CREATE TABLE IF NOT EXISTS conversation_messages (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    conversation_id uuid NOT NULL REFERENCES conversations (id) ON UPDATE CASCADE ON DELETE CASCADE,
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    sender_role varchar(32) NOT NULL,
    sender_id varchar(128) NOT NULL DEFAULT '',
    text text NOT NULL DEFAULT '',
    media_type varchar(64) NOT NULL DEFAULT '',
    media_url text NOT NULL DEFAULT '',
    provider_message_id varchar(128) NOT NULL DEFAULT '',
    status varchar(32) NOT NULL DEFAULT 'sent',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT conversation_messages_sender_role CHECK (sender_role IN ('customer', 'assistant', 'you'))
);

CREATE INDEX IF NOT EXISTS idx_conversation_messages_conversation_id ON conversation_messages (conversation_id, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_conversation_messages_business_id ON conversation_messages (business_id);
CREATE INDEX IF NOT EXISTS idx_conversation_messages_provider_id ON conversation_messages (provider_message_id);

-- +goose Down
DROP TABLE IF EXISTS conversation_messages;
DROP TABLE IF EXISTS conversations;

