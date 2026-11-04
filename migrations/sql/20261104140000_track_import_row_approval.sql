-- +goose Up
ALTER TABLE product_import_rows
    ADD COLUMN approved_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE product_import_rows DROP COLUMN approved_by_user_id;
