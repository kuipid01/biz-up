-- +goose Up
ALTER TABLE categories
    ADD COLUMN business_id uuid REFERENCES businesses (id) ON DELETE CASCADE;

ALTER TABLE categories DROP CONSTRAINT categories_key_key;
CREATE UNIQUE INDEX idx_categories_global_key_unique
    ON categories (key) WHERE business_id IS NULL;
CREATE UNIQUE INDEX idx_categories_business_key_unique
    ON categories (business_id, key) WHERE business_id IS NOT NULL;
CREATE UNIQUE INDEX idx_categories_id_business_unique
    ON categories (id, business_id);

ALTER TABLE product_variants
    ADD COLUMN normal_price_minor bigint NOT NULL DEFAULT 0
    CHECK (normal_price_minor >= 0);

-- +goose Down
ALTER TABLE product_variants DROP COLUMN normal_price_minor;
DROP INDEX idx_categories_id_business_unique;
DROP INDEX idx_categories_business_key_unique;
DROP INDEX idx_categories_global_key_unique;
ALTER TABLE categories ADD CONSTRAINT categories_key_key UNIQUE (key);
ALTER TABLE categories DROP COLUMN business_id;
