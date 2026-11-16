-- +goose Up
ALTER TABLE products
    ADD COLUMN IF NOT EXISTS extra_data jsonb NOT NULL DEFAULT '{}';

ALTER TABLE product_variants
    ADD COLUMN IF NOT EXISTS extra_data jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE product_variants DROP COLUMN IF EXISTS extra_data;
ALTER TABLE products DROP COLUMN IF EXISTS extra_data;
