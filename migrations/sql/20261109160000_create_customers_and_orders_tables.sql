-- +goose Up
ALTER TABLE customers
    ADD COLUMN IF NOT EXISTS first_name varchar(100) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_name varchar(100) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS email varchar(255),
    ADD COLUMN IF NOT EXISTS phone varchar(50),
    ADD COLUMN IF NOT EXISTS avatar_url text,
    ADD COLUMN IF NOT EXISTS notes text;

CREATE INDEX IF NOT EXISTS idx_customers_business_id ON customers (business_id);
CREATE INDEX IF NOT EXISTS idx_customers_email ON customers (business_id, email);
CREATE INDEX IF NOT EXISTS idx_customers_phone ON customers (business_id, phone);
CREATE INDEX IF NOT EXISTS idx_customers_status ON customers (status);

CREATE TABLE IF NOT EXISTS customer_identities (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    customer_id uuid NOT NULL REFERENCES customers (id) ON UPDATE CASCADE ON DELETE CASCADE,
    provider varchar(64) NOT NULL,
    identifier varchar(255) NOT NULL,
    external_id varchar(255),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_customer_identities_provider_identifier UNIQUE (business_id, provider, identifier)
);

CREATE INDEX IF NOT EXISTS idx_customer_identities_customer_id ON customer_identities (customer_id);

CREATE TABLE IF NOT EXISTS customer_sources (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    customer_id uuid NOT NULL REFERENCES customers (id) ON UPDATE CASCADE ON DELETE CASCADE,
    source_type varchar(64) NOT NULL,
    source_id varchar(255),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_customer_sources_customer_id ON customer_sources (customer_id);

CREATE TABLE IF NOT EXISTS customer_addresses (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    customer_id uuid NOT NULL REFERENCES customers (id) ON UPDATE CASCADE ON DELETE CASCADE,
    label varchar(64) NOT NULL DEFAULT '',
    recipient varchar(100) NOT NULL DEFAULT '',
    phone varchar(50),
    address_line_1 varchar(255) NOT NULL,
    address_line_2 varchar(255),
    city varchar(100) NOT NULL DEFAULT '',
    state varchar(100) NOT NULL DEFAULT '',
    country varchar(100) NOT NULL DEFAULT '',
    postal_code varchar(32),
    is_default boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_customer_addresses_customer_id ON customer_addresses (customer_id);

CREATE TABLE IF NOT EXISTS customer_imports (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    status varchar(50) NOT NULL DEFAULT 'pending',
    file_name varchar(255) NOT NULL,
    total_rows integer NOT NULL DEFAULT 0,
    error_count integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_customer_imports_business_id ON customer_imports (business_id);

CREATE TABLE IF NOT EXISTS customer_import_rows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    import_id uuid NOT NULL REFERENCES customer_imports (id) ON UPDATE CASCADE ON DELETE CASCADE,
    row_number integer NOT NULL,
    raw_data text NOT NULL,
    action varchar(20) NOT NULL DEFAULT 'create',
    status varchar(20) NOT NULL DEFAULT 'pending',
    errors text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_customer_import_rows_import_id ON customer_import_rows (import_id);

CREATE TABLE IF NOT EXISTS orders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    customer_id uuid REFERENCES customers (id) ON UPDATE CASCADE ON DELETE SET NULL,
    order_number varchar(64) NOT NULL,
    currency varchar(3) NOT NULL DEFAULT 'NGN',
    subtotal bigint NOT NULL DEFAULT 0,
    discount bigint NOT NULL DEFAULT 0,
    delivery_fee bigint NOT NULL DEFAULT 0,
    tax bigint NOT NULL DEFAULT 0,
    total bigint NOT NULL DEFAULT 0,
    payment_status varchar(32) NOT NULL DEFAULT 'pending',
    fulfillment_status varchar(32) NOT NULL DEFAULT 'unfulfilled',
    order_status varchar(32) NOT NULL DEFAULT 'pending',
    source varchar(64) NOT NULL DEFAULT 'manual',
    conversation_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_orders_business_order_number UNIQUE (business_id, order_number)
);

CREATE INDEX IF NOT EXISTS idx_orders_business_id ON orders (business_id);
CREATE INDEX IF NOT EXISTS idx_orders_customer_id ON orders (customer_id);
CREATE INDEX IF NOT EXISTS idx_orders_order_status ON orders (order_status);
CREATE INDEX IF NOT EXISTS idx_orders_payment_status ON orders (payment_status);

CREATE TABLE IF NOT EXISTS order_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id uuid NOT NULL REFERENCES orders (id) ON UPDATE CASCADE ON DELETE CASCADE,
    product_id uuid REFERENCES products (id) ON UPDATE CASCADE ON DELETE SET NULL,
    variant_id uuid REFERENCES product_variants (id) ON UPDATE CASCADE ON DELETE SET NULL,
    product_name varchar(255) NOT NULL,
    sku varchar(100),
    variant_name varchar(100),
    quantity integer NOT NULL DEFAULT 1,
    unit_price bigint NOT NULL DEFAULT 0,
    total bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_order_items_order_id ON order_items (order_id);

-- +goose Down
DROP TABLE IF EXISTS order_items;
DROP TABLE IF EXISTS orders;
DROP TABLE IF EXISTS customer_import_rows;
DROP TABLE IF EXISTS customer_imports;
DROP TABLE IF EXISTS customer_addresses;
DROP TABLE IF EXISTS customer_sources;
DROP TABLE IF EXISTS customer_identities;
ALTER TABLE customers
    DROP COLUMN IF EXISTS first_name,
    DROP COLUMN IF EXISTS last_name,
    DROP COLUMN IF EXISTS email,
    DROP COLUMN IF EXISTS phone,
    DROP COLUMN IF EXISTS avatar_url,
    DROP COLUMN IF EXISTS notes;

