-- +goose Up

-- One delivery setup per store. Every setting has a safe default, so a store
-- can go live without filling a long form.
CREATE TABLE IF NOT EXISTS delivery_settings (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id       UUID         NOT NULL UNIQUE REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    status            VARCHAR(20)  NOT NULL DEFAULT 'not_set_up',
    mode              VARCHAR(20)  NOT NULL DEFAULT 'delivery_pickup',
    origin_lat        DOUBLE PRECISION,
    origin_lng        DOUBLE PRECISION,
    origin_address    VARCHAR(255) NOT NULL DEFAULT '',
    origin_phone      VARCHAR(50)  NOT NULL DEFAULT '',
    active_method     VARCHAR(20)  NOT NULL DEFAULT 'per_km',
    fallback_method   VARCHAR(20)  NOT NULL DEFAULT '',
    road_factor       NUMERIC(6, 3) NOT NULL DEFAULT 1.3,
    max_distance_km   NUMERIC(8, 2) NOT NULL DEFAULT 12,
    max_fee_minor     BIGINT       NOT NULL DEFAULT 400000,
    free_over_minor   BIGINT       NOT NULL DEFAULT 5000000,
    min_order_minor   BIGINT       NOT NULL DEFAULT 0,
    round_to_minor    BIGINT       NOT NULL DEFAULT 5000,
    near_miss_km      NUMERIC(6, 2) NOT NULL DEFAULT 0,
    hours             JSONB        NOT NULL DEFAULT '{}',
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_delivery_settings_status CHECK (status IN ('not_set_up', 'live', 'paused')),
    CONSTRAINT chk_delivery_settings_mode CHECK (mode IN ('delivery_pickup', 'delivery_only', 'pickup_only')),
    CONSTRAINT chk_delivery_settings_method CHECK (active_method IN ('flat', 'per_km', 'zones', 'provider')),
    CONSTRAINT chk_delivery_settings_fallback CHECK (fallback_method IN ('', 'flat', 'per_km', 'zones', 'provider')),
    CONSTRAINT chk_delivery_settings_origin CHECK (
        (origin_lat IS NULL AND origin_lng IS NULL) OR
        (origin_lat BETWEEN -90 AND 90 AND origin_lng BETWEEN -180 AND 180)
    )
);

-- Numbers for every method are kept separately, so switching back restores the
-- store's earlier pricing instead of resetting it.
CREATE TABLE IF NOT EXISTS delivery_method_config (
    business_id UUID        NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    method      VARCHAR(20) NOT NULL,
    config      JSONB       NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (business_id, method)
);

CREATE TABLE IF NOT EXISTS delivery_zone (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID           NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    name        VARCHAR(120)   NOT NULL,
    kind        VARCHAR(20)    NOT NULL DEFAULT 'band',
    from_km     NUMERIC(8, 2),
    to_km       NUMERIC(8, 2),
    geometry    JSONB          NOT NULL DEFAULT '{}',
    fee_minor   BIGINT         NOT NULL DEFAULT 0,
    priority    INTEGER        NOT NULL DEFAULT 100,
    created_at  TIMESTAMPTZ    NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ    NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_delivery_zone_kind CHECK (kind IN ('band', 'polygon', 'circle')),
    CONSTRAINT chk_delivery_zone_fee CHECK (fee_minor >= 0)
);

CREATE INDEX IF NOT EXISTS idx_delivery_zone_business
    ON delivery_zone (business_id, priority, from_km);

CREATE TABLE IF NOT EXISTS delivery_provider_link (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id   UUID         NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    provider      VARCHAR(40)  NOT NULL,
    credentials   TEXT         NOT NULL DEFAULT '',
    enabled       BOOLEAN      NOT NULL DEFAULT FALSE,
    markup_type   VARCHAR(10)  NOT NULL DEFAULT 'none',
    markup_value  BIGINT       NOT NULL DEFAULT 0,
    priority      INTEGER      NOT NULL DEFAULT 100,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_delivery_provider_link UNIQUE (business_id, provider),
    CONSTRAINT chk_delivery_provider_markup CHECK (markup_type IN ('none', 'flat', 'percent'))
);

-- Quotes are recorded so a disputed fee can be explained from the exact inputs
-- that produced it.
CREATE TABLE IF NOT EXISTS delivery_quote (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id        UUID          NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    order_id           UUID          REFERENCES orders (id) ON UPDATE CASCADE ON DELETE SET NULL,
    address_id         UUID          REFERENCES customer_addresses (id) ON UPDATE CASCADE ON DELETE SET NULL,
    method             VARCHAR(20)   NOT NULL,
    fee_minor          BIGINT        NOT NULL DEFAULT 0,
    currency           VARCHAR(3)    NOT NULL DEFAULT 'NGN',
    distance_km        NUMERIC(8, 2) NOT NULL DEFAULT 0,
    zone_id            UUID          REFERENCES delivery_zone (id) ON UPDATE CASCADE ON DELETE SET NULL,
    provider_quote_ref VARCHAR(120),
    status             VARCHAR(20)   NOT NULL DEFAULT 'offered',
    breakdown          JSONB         NOT NULL DEFAULT '[]',
    applied            JSONB         NOT NULL DEFAULT '[]',
    inputs_hash        VARCHAR(64)   NOT NULL DEFAULT '',
    expires_at         TIMESTAMPTZ   NOT NULL,
    created_at         TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_delivery_quote_status CHECK (status IN ('offered', 'accepted', 'expired', 'superseded'))
);

CREATE INDEX IF NOT EXISTS idx_delivery_quote_business_created
    ON delivery_quote (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_delivery_quote_order ON delivery_quote (order_id);
CREATE INDEX IF NOT EXISTS idx_delivery_quote_hash ON delivery_quote (business_id, inputs_hash);

-- The address book already exists for chat delivery. Add the fields the map
-- picker and the delivery flow need, without replacing the table.
ALTER TABLE customer_addresses ADD COLUMN IF NOT EXISTS latitude DOUBLE PRECISION;
ALTER TABLE customer_addresses ADD COLUMN IF NOT EXISTS longitude DOUBLE PRECISION;
ALTER TABLE customer_addresses ADD COLUMN IF NOT EXISTS landmark VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE customer_addresses ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ;
ALTER TABLE customer_addresses ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_customer_addresses_live
    ON customer_addresses (business_id, customer_id, last_used_at DESC)
    WHERE deleted_at IS NULL;

-- +goose Down

DROP INDEX IF EXISTS idx_customer_addresses_live;
ALTER TABLE customer_addresses DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE customer_addresses DROP COLUMN IF EXISTS last_used_at;
ALTER TABLE customer_addresses DROP COLUMN IF EXISTS landmark;
ALTER TABLE customer_addresses DROP COLUMN IF EXISTS longitude;
ALTER TABLE customer_addresses DROP COLUMN IF EXISTS latitude;

DROP TABLE IF EXISTS delivery_quote;
DROP TABLE IF EXISTS delivery_provider_link;
DROP TABLE IF EXISTS delivery_zone;
DROP TABLE IF EXISTS delivery_method_config;
DROP TABLE IF EXISTS delivery_settings;
