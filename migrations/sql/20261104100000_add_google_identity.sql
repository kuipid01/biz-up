-- +goose Up
ALTER TABLE users
    ALTER COLUMN password_hash DROP NOT NULL;

ALTER TABLE users
    DROP CONSTRAINT users_password_hash_not_empty;

ALTER TABLE users
    ADD COLUMN google_subject varchar(255);

CREATE UNIQUE INDEX idx_users_google_subject ON users (google_subject);

-- +goose Down
DROP INDEX idx_users_google_subject;
ALTER TABLE users DROP COLUMN google_subject;
ALTER TABLE users ALTER COLUMN password_hash SET NOT NULL;
ALTER TABLE users ADD CONSTRAINT users_password_hash_not_empty CHECK (password_hash <> '');
