-- +goose Up

-- Remove duplicate provider events, keeping one deterministic row.
WITH ranked AS (
    SELECT id, ROW_NUMBER() OVER (
        PARTITION BY connection_id, provider_message_id
        ORDER BY created_at ASC, id ASC
    ) AS rn
    FROM channel_webhook_events
    WHERE provider_message_id <> ''
)
DELETE FROM channel_webhook_events WHERE id IN (
    SELECT id FROM ranked WHERE rn > 1
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_channel_webhook_event_provider_id
    ON channel_webhook_events (connection_id, provider_message_id)
    WHERE provider_message_id <> '';

-- Remove duplicate inbound delivery records, preserving the earliest accepted
-- copy and preventing provider retries from creating more.
WITH ranked AS (
    SELECT id, ROW_NUMBER() OVER (
        PARTITION BY connection_id, provider_message_id
        ORDER BY created_at ASC, id ASC
    ) AS rn
    FROM channel_message_deliveries
    WHERE direction = 'inbound' AND provider_message_id <> ''
)
DELETE FROM channel_message_deliveries WHERE id IN (
    SELECT id FROM ranked WHERE rn > 1
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_channel_inbound_delivery_provider_id
    ON channel_message_deliveries (connection_id, provider_message_id)
    WHERE direction = 'inbound' AND provider_message_id <> '';

-- Conversation messages are provider-addressable even though provider IDs are
-- stored on the business's inbox model.
WITH ranked AS (
    SELECT id, ROW_NUMBER() OVER (
        PARTITION BY business_id, provider_message_id
        ORDER BY created_at ASC, id ASC
    ) AS rn
    FROM conversation_messages
    WHERE provider_message_id <> ''
)
DELETE FROM conversation_messages WHERE id IN (
    SELECT id FROM ranked WHERE rn > 1
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_conversation_provider_message
    ON conversation_messages (business_id, provider_message_id)
    WHERE provider_message_id <> '';

-- +goose Down
DROP INDEX IF EXISTS uq_conversation_provider_message;
DROP INDEX IF EXISTS uq_channel_inbound_delivery_provider_id;
DROP INDEX IF EXISTS uq_channel_webhook_event_provider_id;
