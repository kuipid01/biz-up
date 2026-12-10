-- +goose Up
ALTER TABLE delivery_quote ADD COLUMN IF NOT EXISTS context_key VARCHAR(64) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_delivery_quote_context ON delivery_quote (business_id, context_key, status);

-- +goose Down
DROP INDEX IF EXISTS idx_delivery_quote_context;
ALTER TABLE delivery_quote DROP COLUMN IF EXISTS context_key;
