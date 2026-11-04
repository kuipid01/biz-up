-- +goose Up
CREATE TABLE users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    first_name varchar(100) NOT NULL,
    last_name varchar(100) NOT NULL,
    email varchar(320) NOT NULL,
    password_hash text NOT NULL,
    phone varchar(32) NOT NULL DEFAULT '',
    email_verified_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CONSTRAINT users_email_normalized CHECK (email <> '' AND email = lower(btrim(email))),
    CONSTRAINT users_password_hash_not_empty CHECK (password_hash <> '')
);

CREATE UNIQUE INDEX idx_users_email_unique ON users (email);
CREATE INDEX idx_users_deleted_at ON users (deleted_at);

CREATE TABLE businesses (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name varchar(200) NOT NULL,
    description text NOT NULL DEFAULT '',
    business_type varchar(100) NOT NULL,
    country varchar(2) NOT NULL,
    currency varchar(3) NOT NULL,
    status varchar(20) NOT NULL DEFAULT 'active',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CONSTRAINT businesses_country_code CHECK (country ~ '^[A-Z]{2}$'),
    CONSTRAINT businesses_currency_code CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT businesses_status CHECK (status IN ('active', 'suspended', 'closed'))
);

CREATE INDEX idx_businesses_status ON businesses (status);
CREATE INDEX idx_businesses_deleted_at ON businesses (deleted_at);

CREATE TABLE business_members (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users (id) ON UPDATE CASCADE ON DELETE CASCADE,
    business_id uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    role varchar(20) NOT NULL,
    status varchar(20) NOT NULL DEFAULT 'invited',
    joined_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT business_members_role CHECK (role IN ('owner', 'admin', 'manager', 'staff')),
    CONSTRAINT business_members_status CHECK (status IN ('invited', 'active', 'suspended', 'removed')),
    CONSTRAINT business_members_joined_at CHECK (
        (status = 'invited' AND joined_at IS NULL)
        OR (status <> 'invited' AND joined_at IS NOT NULL)
    ),
    CONSTRAINT business_members_user_business_unique UNIQUE (user_id, business_id)
);

CREATE INDEX idx_business_members_user_id ON business_members (user_id);
CREATE INDEX idx_business_members_business_id ON business_members (business_id);

-- +goose Down
DROP TABLE business_members;
DROP TABLE businesses;
DROP TABLE users;
