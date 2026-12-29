-- +goose Up
ALTER TABLE conversations
    ADD COLUMN IF NOT EXISTS assistant_lock_owner VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS assistant_lock_expires_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE conversations
    DROP COLUMN IF EXISTS assistant_lock_expires_at,
    DROP COLUMN IF EXISTS assistant_lock_owner;
