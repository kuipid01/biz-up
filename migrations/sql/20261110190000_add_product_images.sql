-- +goose Up
ALTER TABLE products
    ADD COLUMN images jsonb NOT NULL DEFAULT '[]';

ALTER TABLE product_variants
    ADD COLUMN images jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE product_variants DROP COLUMN images;
ALTER TABLE products DROP COLUMN images;
