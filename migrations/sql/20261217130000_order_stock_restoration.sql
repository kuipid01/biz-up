-- +goose Up

-- Tracks whether this order's items have already been taken from tracked
-- variant stock. Cancelling or refunding restores stock only once.
ALTER TABLE orders
    ADD COLUMN IF NOT EXISTS stock_deducted boolean NOT NULL DEFAULT false;

-- +goose Down

ALTER TABLE orders
    DROP COLUMN IF EXISTS stock_deducted;
