-- +goose Up
-- Persist conversational cart / draft order state and linked pending order ID
-- on each conversation so the AI assistant can add, reduce, or swap items
-- across turns before or during checkout.
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS draft_order jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS active_order_id uuid REFERENCES orders (id) ON UPDATE CASCADE ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_conversations_active_order_id
    ON conversations (active_order_id);

-- +goose Down
DROP INDEX IF EXISTS idx_conversations_active_order_id;

ALTER TABLE conversations
    DROP COLUMN IF EXISTS active_order_id,
    DROP COLUMN IF EXISTS draft_order;
