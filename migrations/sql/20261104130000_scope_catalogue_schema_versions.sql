-- +goose Up
ALTER TABLE business_schema_versions
    DROP CONSTRAINT business_schema_versions_business_id_version_key;

ALTER TABLE business_schema_versions
    ADD CONSTRAINT business_schema_versions_business_category_version_unique
    UNIQUE (business_id, category_id, version);

-- +goose Down
ALTER TABLE business_schema_versions
    DROP CONSTRAINT business_schema_versions_business_category_version_unique;

ALTER TABLE business_schema_versions
    ADD CONSTRAINT business_schema_versions_business_id_version_key
    UNIQUE (business_id, version);
