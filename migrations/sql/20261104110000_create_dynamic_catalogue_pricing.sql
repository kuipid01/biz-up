-- +goose Up
ALTER TABLE businesses
    ADD COLUMN metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD CONSTRAINT businesses_metadata_object CHECK (jsonb_typeof(metadata) = 'object');

CREATE TABLE categories (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key varchar(100) NOT NULL UNIQUE,
    name varchar(200) NOT NULL,
    status varchar(20) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE INDEX idx_categories_deleted_at ON categories (deleted_at);

CREATE TABLE category_attribute_definitions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    category_id uuid NOT NULL REFERENCES categories (id) ON DELETE CASCADE,
    key varchar(100) NOT NULL,
    label varchar(200) NOT NULL,
    value_type varchar(30) NOT NULL CHECK (value_type IN ('string', 'number', 'integer', 'boolean', 'date', 'enum', 'array', 'object')),
    unit varchar(50) NOT NULL DEFAULT '',
    validation_rules jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(validation_rules) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (category_id, key),
    UNIQUE (id, category_id)
);

CREATE TABLE category_attribute_schema_versions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    category_id uuid NOT NULL REFERENCES categories (id) ON DELETE RESTRICT,
    version integer NOT NULL CHECK (version > 0),
    status varchar(20) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'retired')),
    published_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (category_id, version),
    UNIQUE (id, category_id),
    CHECK ((status = 'draft' AND published_at IS NULL) OR (status <> 'draft' AND published_at IS NOT NULL))
);

CREATE TABLE category_schema_attributes (
    schema_version_id uuid NOT NULL REFERENCES category_attribute_schema_versions (id) ON DELETE CASCADE,
    category_id uuid NOT NULL,
    definition_id uuid NOT NULL,
    required boolean NOT NULL DEFAULT false,
    overrides jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(overrides) = 'object'),
    PRIMARY KEY (schema_version_id, definition_id),
    FOREIGN KEY (schema_version_id, category_id) REFERENCES category_attribute_schema_versions (id, category_id) ON DELETE CASCADE,
    FOREIGN KEY (definition_id, category_id) REFERENCES category_attribute_definitions (id, category_id) ON DELETE RESTRICT
);

CREATE TABLE business_attribute_definitions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    key varchar(100) NOT NULL,
    label varchar(200) NOT NULL,
    value_type varchar(30) NOT NULL CHECK (value_type IN ('string', 'number', 'integer', 'boolean', 'date', 'enum', 'array', 'object')),
    unit varchar(50) NOT NULL DEFAULT '',
    validation_rules jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(validation_rules) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (business_id, key),
    UNIQUE (id, business_id)
);

CREATE TABLE business_schema_versions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    category_id uuid NOT NULL REFERENCES categories (id) ON DELETE RESTRICT,
    category_schema_version_id uuid NOT NULL REFERENCES category_attribute_schema_versions (id) ON DELETE RESTRICT,
    version integer NOT NULL CHECK (version > 0),
    status varchar(20) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'retired')),
    published_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (business_id, version),
    UNIQUE (id, business_id),
    UNIQUE (id, business_id, category_id),
    FOREIGN KEY (category_schema_version_id, category_id) REFERENCES category_attribute_schema_versions (id, category_id) ON DELETE RESTRICT,
    CHECK ((status = 'draft' AND published_at IS NULL) OR (status <> 'draft' AND published_at IS NOT NULL))
);
CREATE INDEX idx_business_schema_versions_category_schema ON business_schema_versions (category_schema_version_id);

CREATE TABLE business_schema_attributes (
    schema_version_id uuid NOT NULL,
    business_id uuid NOT NULL,
    definition_id uuid NOT NULL,
    required boolean NOT NULL DEFAULT false,
    overrides jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(overrides) = 'object'),
    PRIMARY KEY (schema_version_id, definition_id),
    FOREIGN KEY (schema_version_id, business_id) REFERENCES business_schema_versions (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (definition_id, business_id) REFERENCES business_attribute_definitions (id, business_id) ON DELETE RESTRICT
);

CREATE TABLE products (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    category_id uuid NOT NULL REFERENCES categories (id) ON DELETE RESTRICT,
    schema_version_id uuid NOT NULL,
    title varchar(250) NOT NULL,
    description text NOT NULL DEFAULT '',
    status varchar(20) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'active', 'archived')),
    attributes jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(attributes) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    UNIQUE (id, business_id),
    UNIQUE (id, business_id, category_id),
    FOREIGN KEY (schema_version_id, business_id, category_id) REFERENCES business_schema_versions (id, business_id, category_id) ON DELETE RESTRICT
);
CREATE INDEX idx_products_business_category_status ON products (business_id, category_id, status);
CREATE INDEX idx_products_schema_version_id ON products (schema_version_id);
CREATE INDEX idx_products_deleted_at ON products (deleted_at);

CREATE TABLE product_variants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    product_id uuid NOT NULL,
    sku varchar(100) NOT NULL,
    barcode varchar(100) NOT NULL DEFAULT '',
    status varchar(20) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'active', 'archived')),
    options jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(options) = 'object'),
    attributes jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(attributes) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    UNIQUE (business_id, sku),
    UNIQUE (id, business_id),
    UNIQUE (id, business_id, product_id),
    FOREIGN KEY (product_id, business_id) REFERENCES products (id, business_id) ON DELETE CASCADE
);
CREATE INDEX idx_product_variants_product_id ON product_variants (product_id);
CREATE INDEX idx_product_variants_deleted_at ON product_variants (deleted_at);

CREATE TABLE product_imports (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    created_by_user_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    source_platform varchar(30) NOT NULL DEFAULT 'custom' CHECK (source_platform IN ('shopify', 'woocommerce', 'custom', 'external', 'unknown')),
    status varchar(30) NOT NULL DEFAULT 'uploaded' CHECK (status IN ('uploaded', 'detecting', 'mapping_review', 'staging', 'preview_ready', 'approved', 'committing', 'completed', 'completed_with_errors', 'failed', 'cancelled')),
    original_file_ref text NOT NULL,
    original_filename varchar(255) NOT NULL DEFAULT '',
    file_mime_type varchar(150) NOT NULL DEFAULT '',
    file_size_bytes bigint NOT NULL DEFAULT 0 CHECK (file_size_bytes >= 0),
    file_sha256 char(64) NOT NULL,
    detected_structure jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(detected_structure) = 'object'),
    error_summary jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(error_summary) = 'array'),
    total_rows integer NOT NULL DEFAULT 0 CHECK (total_rows >= 0),
    valid_rows integer NOT NULL DEFAULT 0 CHECK (valid_rows >= 0),
    failed_rows integer NOT NULL DEFAULT 0 CHECK (failed_rows >= 0),
    approved_at timestamptz,
    completed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, business_id)
);
CREATE INDEX idx_product_imports_business_status ON product_imports (business_id, status);

CREATE TABLE product_import_mappings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    import_id uuid NOT NULL,
    business_id uuid NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    target_schema_version_id uuid NOT NULL,
    mapping_config jsonb NOT NULL CHECK (jsonb_typeof(mapping_config) = 'object'),
    status varchar(20) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'approved', 'retired')),
    created_by_user_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    approved_by_user_id uuid REFERENCES users (id) ON DELETE RESTRICT,
    approved_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (import_id, version),
    UNIQUE (id, import_id),
    FOREIGN KEY (import_id, business_id) REFERENCES product_imports (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (target_schema_version_id, business_id) REFERENCES business_schema_versions (id, business_id) ON DELETE RESTRICT
);

CREATE TABLE product_import_rows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    import_id uuid NOT NULL,
    business_id uuid NOT NULL,
    mapping_id uuid NOT NULL,
    row_number integer NOT NULL CHECK (row_number > 0),
    raw_data jsonb NOT NULL CHECK (jsonb_typeof(raw_data) = 'object'),
    candidate_data jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(candidate_data) = 'object'),
    grouping_key varchar(255) NOT NULL DEFAULT '',
    parent_row_id uuid REFERENCES product_import_rows (id) ON DELETE SET NULL,
    duplicate_matches jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(duplicate_matches) = 'array'),
    validation_errors jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(validation_errors) = 'array'),
    status varchar(20) NOT NULL DEFAULT 'staged' CHECK (status IN ('staged', 'valid', 'invalid', 'needs_review', 'approved', 'committed', 'failed', 'skipped')),
    approved_at timestamptz,
    result_product_id uuid,
    result_variant_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (import_id, row_number),
    UNIQUE (id, import_id),
    FOREIGN KEY (mapping_id, import_id) REFERENCES product_import_mappings (id, import_id) ON DELETE RESTRICT,
    FOREIGN KEY (import_id, business_id) REFERENCES product_imports (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (result_product_id) REFERENCES products (id) ON DELETE SET NULL,
    FOREIGN KEY (result_variant_id) REFERENCES product_variants (id) ON DELETE SET NULL,
    CHECK (parent_row_id IS NULL OR parent_row_id <> id)
);
CREATE INDEX idx_product_import_rows_status ON product_import_rows (import_id, status);

CREATE TABLE product_data_provenance (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id uuid REFERENCES products (id) ON DELETE RESTRICT,
    product_variant_id uuid REFERENCES product_variants (id) ON DELETE RESTRICT,
    field_key varchar(150) NOT NULL,
    source varchar(30) NOT NULL CHECK (source IN ('merchant_input', 'csv_import', 'external_integration', 'ai_extraction', 'ai_enrichment')),
    previous_value jsonb,
    new_value jsonb,
    confidence numeric(5,4) CHECK (confidence IS NULL OR confidence BETWEEN 0 AND 1),
    review_status varchar(20) NOT NULL DEFAULT 'not_required' CHECK (review_status IN ('pending', 'approved', 'rejected', 'not_required')),
    import_row_id uuid REFERENCES product_import_rows (id) ON DELETE RESTRICT,
    actor_user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    reviewed_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    reviewed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((product_id IS NOT NULL)::integer + (product_variant_id IS NOT NULL)::integer = 1),
    CHECK ((source NOT IN ('ai_extraction', 'ai_enrichment') AND review_status = 'not_required')
        OR (source IN ('ai_extraction', 'ai_enrichment') AND review_status <> 'not_required'))
);
CREATE INDEX idx_product_data_provenance_product ON product_data_provenance (product_id, created_at);
CREATE INDEX idx_product_data_provenance_variant ON product_data_provenance (product_variant_id, created_at);

CREATE TABLE customers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    status varchar(20) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive', 'blocked')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    UNIQUE (id, business_id)
);
CREATE UNIQUE INDEX idx_customers_business_user_unique ON customers (business_id, user_id) WHERE user_id IS NOT NULL;
CREATE INDEX idx_customers_business_id ON customers (business_id);

CREATE TABLE customer_category_preferences (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id uuid NOT NULL REFERENCES customers (id) ON DELETE CASCADE,
    category_id uuid NOT NULL REFERENCES categories (id) ON DELETE CASCADE,
    rank integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (customer_id, category_id)
);

CREATE TABLE customer_budget_preferences (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id uuid NOT NULL REFERENCES customers (id) ON DELETE CASCADE,
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    min_amount_minor bigint,
    max_amount_minor bigint,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (min_amount_minor IS NULL OR min_amount_minor >= 0),
    CHECK (max_amount_minor IS NULL OR max_amount_minor >= 0),
    CHECK (min_amount_minor IS NULL OR max_amount_minor IS NULL OR min_amount_minor <= max_amount_minor)
);
CREATE INDEX idx_customer_budget_preferences_customer_id ON customer_budget_preferences (customer_id);

CREATE TABLE customer_attribute_preferences (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id uuid NOT NULL REFERENCES customers (id) ON DELETE CASCADE,
    attribute_key varchar(100) NOT NULL,
    preferred_value jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_customer_attribute_preferences_customer_key ON customer_attribute_preferences (customer_id, attribute_key);

CREATE TABLE customer_segments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    key varchar(100) NOT NULL,
    name varchar(200) NOT NULL,
    status varchar(20) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    UNIQUE (business_id, key),
    UNIQUE (id, business_id)
);

CREATE TABLE customer_segment_memberships (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    customer_id uuid NOT NULL,
    segment_id uuid NOT NULL,
    effective_from timestamptz NOT NULL,
    effective_to timestamptz,
    CHECK (effective_to IS NULL OR effective_to > effective_from),
    FOREIGN KEY (customer_id, business_id) REFERENCES customers (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (segment_id, business_id) REFERENCES customer_segments (id, business_id) ON DELETE CASCADE
);
CREATE INDEX idx_customer_segment_membership_customer_dates ON customer_segment_memberships (customer_id, effective_from, effective_to);

CREATE TABLE business_pricing_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    version integer NOT NULL CHECK (version > 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    min_amount_minor bigint NOT NULL CHECK (min_amount_minor >= 0),
    max_amount_minor bigint NOT NULL CHECK (max_amount_minor >= min_amount_minor),
    max_discount_bps integer NOT NULL CHECK (max_discount_bps BETWEEN 0 AND 10000),
    negotiation_enabled boolean NOT NULL DEFAULT false,
    effective_from timestamptz NOT NULL,
    effective_to timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (business_id, version),
    CHECK (effective_to IS NULL OR effective_to > effective_from)
);
CREATE INDEX idx_business_pricing_policies_effective ON business_pricing_policies (business_id, effective_from, effective_to);

CREATE TABLE category_pricing_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    category_id uuid NOT NULL REFERENCES categories (id) ON DELETE CASCADE,
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    list_price_minor bigint CHECK (list_price_minor IS NULL OR list_price_minor >= 0),
    min_amount_minor bigint CHECK (min_amount_minor IS NULL OR min_amount_minor >= 0),
    max_discount_bps integer CHECK (max_discount_bps IS NULL OR max_discount_bps BETWEEN 0 AND 10000),
    negotiation_enabled boolean,
    effective_from timestamptz NOT NULL,
    effective_to timestamptz,
    CHECK (effective_to IS NULL OR effective_to > effective_from)
);
CREATE INDEX idx_category_pricing_policies_scope ON category_pricing_policies (business_id, category_id, effective_from, effective_to);

CREATE TABLE product_pricing_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    product_id uuid,
    product_variant_id uuid,
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    list_price_minor bigint CHECK (list_price_minor IS NULL OR list_price_minor >= 0),
    min_amount_minor bigint CHECK (min_amount_minor IS NULL OR min_amount_minor >= 0),
    max_discount_bps integer CHECK (max_discount_bps IS NULL OR max_discount_bps BETWEEN 0 AND 10000),
    negotiation_enabled boolean,
    effective_from timestamptz NOT NULL,
    effective_to timestamptz,
    CHECK ((product_id IS NOT NULL)::integer + (product_variant_id IS NOT NULL)::integer = 1),
    CHECK (effective_to IS NULL OR effective_to > effective_from),
    FOREIGN KEY (product_id, business_id) REFERENCES products (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (product_variant_id, business_id) REFERENCES product_variants (id, business_id) ON DELETE CASCADE
);
CREATE INDEX idx_product_pricing_policies_product ON product_pricing_policies (business_id, product_id, effective_from, effective_to);
CREATE INDEX idx_product_pricing_policies_variant ON product_pricing_policies (business_id, product_variant_id, effective_from, effective_to);

CREATE TABLE customer_pricing_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    customer_id uuid NOT NULL,
    product_id uuid,
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    price_minor bigint CHECK (price_minor IS NULL OR price_minor >= 0),
    max_discount_bps integer CHECK (max_discount_bps IS NULL OR max_discount_bps BETWEEN 0 AND 10000),
    effective_from timestamptz NOT NULL,
    effective_to timestamptz,
    CHECK (effective_to IS NULL OR effective_to > effective_from),
    FOREIGN KEY (customer_id, business_id) REFERENCES customers (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (product_id, business_id) REFERENCES products (id, business_id) ON DELETE CASCADE
);
CREATE INDEX idx_customer_pricing_policies_scope ON customer_pricing_policies (business_id, customer_id, product_id, effective_from, effective_to);

CREATE TABLE customer_segment_pricing_policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    segment_id uuid NOT NULL,
    category_id uuid REFERENCES categories (id) ON DELETE CASCADE,
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    price_minor bigint CHECK (price_minor IS NULL OR price_minor >= 0),
    max_discount_bps integer CHECK (max_discount_bps IS NULL OR max_discount_bps BETWEEN 0 AND 10000),
    effective_from timestamptz NOT NULL,
    effective_to timestamptz,
    CHECK (effective_to IS NULL OR effective_to > effective_from),
    FOREIGN KEY (segment_id, business_id) REFERENCES customer_segments (id, business_id) ON DELETE CASCADE
);
CREATE INDEX idx_customer_segment_pricing_scope ON customer_segment_pricing_policies (business_id, segment_id, category_id, effective_from, effective_to);

CREATE TABLE negotiation_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    customer_id uuid NOT NULL,
    variant_id uuid NOT NULL,
    status varchar(20) NOT NULL CHECK (status IN ('open', 'completed', 'cancelled', 'expired')),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (customer_id, business_id) REFERENCES customers (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (variant_id, business_id) REFERENCES product_variants (id, business_id) ON DELETE CASCADE
);
CREATE INDEX idx_negotiation_sessions_business_customer ON negotiation_sessions (business_id, customer_id);
CREATE INDEX idx_negotiation_sessions_status_expiry ON negotiation_sessions (status, expires_at);

CREATE TABLE price_offers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id uuid NOT NULL REFERENCES negotiation_sessions (id) ON DELETE CASCADE,
    amount_minor bigint NOT NULL CHECK (amount_minor >= 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    reference_price_minor bigint NOT NULL CHECK (reference_price_minor >= 0),
    minimum_allowed_minor bigint NOT NULL CHECK (minimum_allowed_minor >= 0),
    maximum_allowed_minor bigint NOT NULL CHECK (maximum_allowed_minor >= minimum_allowed_minor),
    policy_references jsonb NOT NULL CHECK (jsonb_typeof(policy_references) = 'object'),
    policy_version integer NOT NULL CHECK (policy_version > 0),
    status varchar(20) NOT NULL CHECK (status IN ('proposed', 'validated', 'communicated', 'accepted', 'rejected', 'expired', 'superseded', 'invalidated')),
    ai_proposed_amount_minor bigint CHECK (ai_proposed_amount_minor IS NULL OR ai_proposed_amount_minor >= 0),
    expires_at timestamptz NOT NULL,
    supersedes_offer_id uuid REFERENCES price_offers (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (amount_minor BETWEEN minimum_allowed_minor AND maximum_allowed_minor)
);
CREATE INDEX idx_price_offers_session_status ON price_offers (session_id, status);
CREATE INDEX idx_price_offers_expiry ON price_offers (expires_at);

CREATE TABLE pricing_audit_logs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    session_id uuid REFERENCES negotiation_sessions (id) ON DELETE SET NULL,
    offer_id uuid REFERENCES price_offers (id) ON DELETE SET NULL,
    event varchar(50) NOT NULL,
    policy_refs jsonb NOT NULL CHECK (jsonb_typeof(policy_refs) = 'object'),
    decision text NOT NULL,
    actor_source varchar(30) NOT NULL CHECK (actor_source IN ('merchant', 'customer', 'system', 'ai_suggestion')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_pricing_audit_business_created ON pricing_audit_logs (business_id, created_at);

CREATE TABLE product_interactions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    customer_id uuid,
    product_id uuid NOT NULL,
    variant_id uuid,
    event_type varchar(30) NOT NULL CHECK (event_type IN ('view', 'save', 'share', 'add_to_cart', 'purchase', 'dismiss')),
    source varchar(30) NOT NULL CHECK (source IN ('customer', 'merchant', 'system')),
    occurred_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (customer_id) REFERENCES customers (id) ON DELETE SET NULL,
    FOREIGN KEY (product_id, business_id) REFERENCES products (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (variant_id, business_id, product_id) REFERENCES product_variants (id, business_id, product_id) ON DELETE RESTRICT
);
CREATE INDEX idx_product_interactions_business_occurred ON product_interactions (business_id, occurred_at);
CREATE INDEX idx_product_interactions_customer_id ON product_interactions (customer_id, occurred_at);

CREATE TABLE recommendation_histories (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id uuid NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    customer_id uuid NOT NULL,
    model_or_rule_version varchar(100) NOT NULL,
    context_references jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(context_references) = 'object'),
    feedback varchar(30) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (customer_id, business_id) REFERENCES customers (id, business_id) ON DELETE CASCADE
);
CREATE INDEX idx_recommendation_histories_customer_created ON recommendation_histories (customer_id, created_at);

CREATE TABLE recommendation_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    recommendation_history_id uuid NOT NULL REFERENCES recommendation_histories (id) ON DELETE CASCADE,
    business_id uuid NOT NULL,
    product_id uuid NOT NULL,
    variant_id uuid,
    rank integer NOT NULL CHECK (rank > 0),
    explanation text NOT NULL DEFAULT '',
    UNIQUE (recommendation_history_id, rank),
    FOREIGN KEY (product_id, business_id) REFERENCES products (id, business_id) ON DELETE CASCADE,
    FOREIGN KEY (variant_id, business_id, product_id) REFERENCES product_variants (id, business_id, product_id) ON DELETE RESTRICT
);

-- +goose Down
DROP TABLE recommendation_items;
DROP TABLE recommendation_histories;
DROP TABLE product_interactions;
DROP TABLE pricing_audit_logs;
DROP TABLE price_offers;
DROP TABLE negotiation_sessions;
DROP TABLE customer_segment_pricing_policies;
DROP TABLE customer_pricing_policies;
DROP TABLE product_pricing_policies;
DROP TABLE category_pricing_policies;
DROP TABLE business_pricing_policies;
DROP TABLE customer_segment_memberships;
DROP TABLE customer_segments;
DROP TABLE customer_attribute_preferences;
DROP TABLE customer_budget_preferences;
DROP TABLE customer_category_preferences;
DROP TABLE customers;
DROP TABLE product_data_provenance;
DROP TABLE product_import_rows;
DROP TABLE product_import_mappings;
DROP TABLE product_imports;
DROP TABLE product_variants;
DROP TABLE products;
DROP TABLE business_schema_attributes;
DROP TABLE business_schema_versions;
DROP TABLE business_attribute_definitions;
DROP TABLE category_schema_attributes;
DROP TABLE category_attribute_schema_versions;
DROP TABLE category_attribute_definitions;
DROP TABLE categories;
ALTER TABLE businesses DROP CONSTRAINT businesses_metadata_object;
ALTER TABLE businesses DROP COLUMN metadata;
