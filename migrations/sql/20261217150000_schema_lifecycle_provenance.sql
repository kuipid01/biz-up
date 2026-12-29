-- +goose Up
-- Product schema migrations write provenance with their own source value.
ALTER TABLE product_data_provenance
    DROP CONSTRAINT IF EXISTS product_data_provenance_source_check;

ALTER TABLE product_data_provenance
    ADD CONSTRAINT product_data_provenance_source_check
    CHECK (source IN (
        'merchant_input',
        'csv_import',
        'external_integration',
        'ai_extraction',
        'ai_enrichment',
        'schema_migration'
    ));

-- +goose Down
ALTER TABLE product_data_provenance
    DROP CONSTRAINT IF EXISTS product_data_provenance_source_check;

ALTER TABLE product_data_provenance
    ADD CONSTRAINT product_data_provenance_source_check
    CHECK (source IN (
        'merchant_input',
        'csv_import',
        'external_integration',
        'ai_extraction',
        'ai_enrichment'
    ));
