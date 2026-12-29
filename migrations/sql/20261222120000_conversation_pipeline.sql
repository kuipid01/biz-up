-- +goose Up

-- Conversation-level processing state: one worker owns one conversation at a
-- time through a leased row with a fencing token. Web/checkout turn mutual
-- exclusion reuses assistant_lock_owner / assistant_lock_expires_at so the
-- pipeline and the web checkout path coordinate on the same lock.
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS processing_state VARCHAR(20) NOT NULL DEFAULT 'idle',
    ADD COLUMN IF NOT EXISTS pipeline_locked_by VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS pipeline_lease_expires_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS fencing_token BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_processed_sequence BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS next_attempt_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS attempt_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS inbound_sequence BIGINT NOT NULL DEFAULT 0;

ALTER TABLE conversation_messages
    ADD COLUMN IF NOT EXISTS sequence BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS processing_status VARCHAR(20) NOT NULL DEFAULT 'processed',
    ADD COLUMN IF NOT EXISTS processing_attempts INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS processed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS processing_error TEXT NOT NULL DEFAULT '';

-- Backfill FIFO sequence for existing rows, oldest first per conversation.
WITH ranked AS (
    SELECT id, ROW_NUMBER() OVER (
        PARTITION BY conversation_id ORDER BY created_at ASC, id ASC
    ) AS rn
    FROM conversation_messages
)
UPDATE conversation_messages m
SET sequence = ranked.rn
FROM ranked
WHERE m.id = ranked.id AND m.sequence = 0;

UPDATE conversations c
SET inbound_sequence = ranked.max_seq
FROM (
    SELECT conversation_id, MAX(sequence) AS max_seq
    FROM conversation_messages
    GROUP BY conversation_id
) ranked
WHERE c.id = ranked.conversation_id AND c.inbound_sequence < ranked.max_seq;

CREATE UNIQUE INDEX IF NOT EXISTS uq_conversation_message_sequence
    ON conversation_messages (conversation_id, sequence)
    WHERE sequence > 0;

CREATE INDEX IF NOT EXISTS idx_conversation_messages_pending
    ON conversation_messages (conversation_id, processing_status, sequence)
    WHERE processing_status IN ('pending', 'processing');

CREATE INDEX IF NOT EXISTS idx_conversations_claimable
    ON conversations (processing_state, next_attempt_at)
    WHERE status = 'assistant';

CREATE INDEX IF NOT EXISTS idx_conversations_pipeline_lease
    ON conversations (processing_state, pipeline_lease_expires_at);

-- One durable identity per logical AI processing operation.
CREATE TABLE IF NOT EXISTS conversation_turns (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    conversation_id UUID NOT NULL REFERENCES conversations (id) ON UPDATE CASCADE ON DELETE CASCADE,
    status VARCHAR(20) NOT NULL DEFAULT 'processing',
    first_sequence BIGINT NOT NULL DEFAULT 0,
    last_sequence BIGINT NOT NULL DEFAULT 0,
    included_message_ids JSONB NOT NULL DEFAULT '[]',
    ai_attempts INTEGER NOT NULL DEFAULT 0,
    response_text TEXT NOT NULL DEFAULT '',
    response_metadata JSONB NOT NULL DEFAULT '{}',
    error TEXT NOT NULL DEFAULT '',
    worker_id VARCHAR(128) NOT NULL DEFAULT '',
    fencing_token BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT conversation_turns_status CHECK (status IN ('processing', 'completed', 'retry_wait', 'failed'))
);

CREATE INDEX IF NOT EXISTS idx_conversation_turns_conversation
    ON conversation_turns (conversation_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_conversation_turns_status
    ON conversation_turns (status, updated_at);

-- Persist every generated customer-facing response before any WhatsApp send.
CREATE TABLE IF NOT EXISTS outbound_messages (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    conversation_id UUID NOT NULL REFERENCES conversations (id) ON UPDATE CASCADE ON DELETE CASCADE,
    turn_id UUID REFERENCES conversation_turns (id) ON UPDATE CASCADE ON DELETE SET NULL,
    conversation_message_id UUID REFERENCES conversation_messages (id) ON UPDATE CASCADE ON DELETE SET NULL,
    response_sequence BIGINT NOT NULL DEFAULT 0,
    content TEXT NOT NULL DEFAULT '',
    message_type VARCHAR(32) NOT NULL DEFAULT 'TEXT',
    metadata JSONB NOT NULL DEFAULT '{}',
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    provider_message_id VARCHAR(128) NOT NULL DEFAULT '',
    attempt_count INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_by VARCHAR(128) NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    sent_at TIMESTAMPTZ,
    delivered_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT outbound_messages_status CHECK (status IN ('pending', 'sending', 'retry_wait', 'sent', 'delivered', 'read', 'failed'))
);

CREATE INDEX IF NOT EXISTS idx_outbound_messages_ready
    ON outbound_messages (status, next_attempt_at, created_at);
CREATE INDEX IF NOT EXISTS idx_outbound_messages_conversation
    ON outbound_messages (conversation_id, response_sequence, created_at);
CREATE INDEX IF NOT EXISTS idx_outbound_messages_turn
    ON outbound_messages (turn_id);
CREATE INDEX IF NOT EXISTS idx_outbound_messages_message
    ON outbound_messages (conversation_message_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_outbound_messages_provider_id
    ON outbound_messages (provider_message_id)
    WHERE provider_message_id <> '';

-- +goose Down
DROP INDEX IF EXISTS uq_outbound_messages_provider_id;
DROP INDEX IF EXISTS idx_outbound_messages_message;
DROP INDEX IF EXISTS idx_outbound_messages_turn;
DROP INDEX IF EXISTS idx_outbound_messages_conversation;
DROP INDEX IF EXISTS idx_outbound_messages_ready;
DROP TABLE IF EXISTS outbound_messages;
DROP INDEX IF EXISTS idx_conversation_turns_status;
DROP INDEX IF EXISTS idx_conversation_turns_conversation;
DROP TABLE IF EXISTS conversation_turns;
DROP INDEX IF EXISTS idx_conversations_pipeline_lease;
DROP INDEX IF EXISTS idx_conversations_claimable;
DROP INDEX IF EXISTS idx_conversation_messages_pending;
DROP INDEX IF EXISTS uq_conversation_message_sequence;
ALTER TABLE conversation_messages
    DROP COLUMN IF EXISTS processing_error,
    DROP COLUMN IF EXISTS processed_at,
    DROP COLUMN IF EXISTS processing_attempts,
    DROP COLUMN IF EXISTS processing_status,
    DROP COLUMN IF EXISTS sequence;
ALTER TABLE conversations
    DROP COLUMN IF EXISTS inbound_sequence,
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS attempt_count,
    DROP COLUMN IF EXISTS next_attempt_at,
    DROP COLUMN IF EXISTS last_processed_sequence,
    DROP COLUMN IF EXISTS fencing_token,
    DROP COLUMN IF EXISTS pipeline_lease_expires_at,
    DROP COLUMN IF EXISTS pipeline_locked_by,
    DROP COLUMN IF EXISTS processing_state;
