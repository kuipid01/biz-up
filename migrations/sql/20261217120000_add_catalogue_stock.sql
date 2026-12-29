-- +goose Up

-- Variant stock tracking. stock_quantity NULL means the merchant does not
-- track stock for that variant; order deduction and low-stock alerts skip it.
ALTER TABLE product_variants
    ADD COLUMN IF NOT EXISTS stock_quantity integer,
    ADD COLUMN IF NOT EXISTS low_stock_threshold integer NOT NULL DEFAULT 0;

ALTER TABLE product_variants
    ADD CONSTRAINT product_variants_stock_quantity_non_negative
    CHECK (stock_quantity IS NULL OR stock_quantity >= 0);

ALTER TABLE product_variants
    ADD CONSTRAINT product_variants_low_stock_threshold_non_negative
    CHECK (low_stock_threshold >= 0);

CREATE INDEX IF NOT EXISTS idx_product_variants_business_stock
    ON product_variants (business_id)
    WHERE stock_quantity IS NOT NULL;

-- +goose Down

DROP INDEX IF EXISTS idx_product_variants_business_stock;
ALTER TABLE product_variants
    DROP CONSTRAINT IF EXISTS product_variants_low_stock_threshold_non_negative,
    DROP CONSTRAINT IF EXISTS product_variants_stock_quantity_non_negative;
ALTER TABLE product_variants
    DROP COLUMN IF EXISTS low_stock_threshold,
    DROP COLUMN IF EXISTS stock_quantity;
