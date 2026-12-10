-- +goose Up
ALTER TABLE orders ADD COLUMN IF NOT EXISTS delivery_state VARCHAR(32) NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN IF NOT EXISTS delivery_quote_id UUID REFERENCES delivery_quote (id) ON UPDATE CASCADE ON DELETE SET NULL;
ALTER TABLE delivery_quote ADD COLUMN IF NOT EXISTS distance_method VARCHAR(20) NOT NULL DEFAULT 'haversine';
ALTER TABLE order_deliveries ADD COLUMN IF NOT EXISTS distance_km NUMERIC(8,2) NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_orders_delivery_quote ON orders (delivery_quote_id);
ALTER TABLE delivery_provider_link ADD COLUMN IF NOT EXISTS recent_results JSONB NOT NULL DEFAULT '[]';
ALTER TABLE delivery_provider_link ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT '';
ALTER TABLE delivery_provider_link ADD COLUMN IF NOT EXISTS last_tested_at TIMESTAMPTZ;

-- +goose Down
DROP INDEX IF EXISTS idx_orders_delivery_quote;
ALTER TABLE delivery_provider_link DROP COLUMN IF EXISTS last_tested_at;
ALTER TABLE delivery_provider_link DROP COLUMN IF EXISTS last_error;
ALTER TABLE delivery_provider_link DROP COLUMN IF EXISTS recent_results;
ALTER TABLE order_deliveries DROP COLUMN IF EXISTS distance_km;
ALTER TABLE delivery_quote DROP COLUMN IF EXISTS distance_method;
ALTER TABLE orders DROP COLUMN IF EXISTS delivery_quote_id;
ALTER TABLE orders DROP COLUMN IF EXISTS delivery_state;
