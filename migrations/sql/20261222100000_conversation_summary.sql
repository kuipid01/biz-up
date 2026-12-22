-- +goose Up
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS conversation_summary JSONB NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS summarized_up_to_message_id UUID,
    ADD COLUMN IF NOT EXISTS summarized_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE conversations
    DROP COLUMN IF EXISTS summarized_at,
    DROP COLUMN IF EXISTS summarized_up_to_message_id,
    DROP COLUMN IF EXISTS conversation_summary;