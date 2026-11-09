-- +goose Up
CREATE TABLE auth_email_challenges (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose varchar(32) NOT NULL CHECK (purpose IN ('verify_email', 'reset_password')),
    code_hash char(64) NOT NULL,
    expires_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    consumed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT auth_email_challenges_user_purpose_unique UNIQUE (user_id, purpose)
);

CREATE INDEX auth_email_challenges_expires_at_idx
    ON auth_email_challenges (expires_at);

-- +goose Down
DROP TABLE auth_email_challenges;
