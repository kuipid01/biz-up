-- +goose Up

ALTER TABLE payment_configs
    ADD COLUMN IF NOT EXISTS pay_connect_preferred_provider VARCHAR(40) NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE payment_configs
    DROP COLUMN IF EXISTS pay_connect_preferred_provider;