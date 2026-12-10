-- +goose Up

CREATE TABLE IF NOT EXISTS payment_settings (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id     UUID        NOT NULL UNIQUE,
    enabled_methods JSONB       NOT NULL DEFAULT '[]',
    cod_enabled     BOOLEAN     NOT NULL DEFAULT FALSE,
    cod_rules       JSONB       NOT NULL DEFAULT '{}',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS bank_accounts (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_settings_id UUID        NOT NULL REFERENCES payment_settings (id) ON DELETE CASCADE,
    business_id         UUID        NOT NULL,
    bank_name           VARCHAR(120) NOT NULL,
    bank_code           VARCHAR(40)  NOT NULL DEFAULT '',
    account_number      VARCHAR(20)  NOT NULL,
    account_name        VARCHAR(180) NOT NULL,
    is_default          BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bank_accounts_business ON bank_accounts (business_id);
CREATE INDEX IF NOT EXISTS idx_bank_accounts_settings ON bank_accounts (payment_settings_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bank_accounts_one_default
    ON bank_accounts (payment_settings_id) WHERE is_default = TRUE;

CREATE TABLE IF NOT EXISTS payconnect_connections (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id        UUID         NOT NULL UNIQUE,
    api_key            TEXT         NOT NULL DEFAULT '',
    key_last4          VARCHAR(4)   NOT NULL DEFAULT '',
    base_url           VARCHAR(255) NOT NULL DEFAULT '',
    connected          BOOLEAN      NOT NULL DEFAULT FALSE,
    preferred_provider VARCHAR(40)  NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

INSERT INTO payment_settings (business_id, enabled_methods, cod_enabled, cod_rules)
SELECT business_id, enabled_methods, cod_enabled, cod_rules
FROM payment_configs
ON CONFLICT (business_id) DO NOTHING;

INSERT INTO payconnect_connections (
    business_id, api_key, key_last4, base_url, connected, preferred_provider
)
SELECT
    business_id, pay_connect_api_key, pay_connect_key_last4,
    pay_connect_base_url, pay_connect_connected, pay_connect_preferred_provider
FROM payment_configs
WHERE pay_connect_connected = TRUE OR pay_connect_api_key <> ''
ON CONFLICT (business_id) DO NOTHING;

WITH candidates AS (
    SELECT
        settings.id AS payment_settings_id,
        settings.business_id,
        account.value AS details,
        account.ordinality AS position
    FROM payment_configs AS config
    JOIN payment_settings AS settings USING (business_id)
    CROSS JOIN LATERAL jsonb_array_elements(
        CASE
            WHEN jsonb_typeof(config.bank_details -> 'accounts') = 'array'
                THEN config.bank_details -> 'accounts'
            ELSE '[]'::jsonb
        END
    ) WITH ORDINALITY AS account(value, ordinality)

    UNION ALL

    SELECT
        settings.id AS payment_settings_id,
        settings.business_id,
        config.bank_details AS details,
        1 AS position
    FROM payment_configs AS config
    JOIN payment_settings AS settings USING (business_id)
    WHERE CASE
        WHEN jsonb_typeof(config.bank_details -> 'accounts') = 'array'
            THEN jsonb_array_length(config.bank_details -> 'accounts') = 0
        ELSE TRUE
    END
),
ranked AS (
    SELECT
        payment_settings_id,
        business_id,
        details,
        row_number() OVER (
            PARTITION BY business_id
            ORDER BY lower(COALESCE(
                details ->> 'is_default',
                details ->> 'isDefault',
                details ->> 'is_primary',
                details ->> 'isPrimary',
                ''
            )) = 'true' DESC,
                     position
        ) AS position
    FROM candidates
    WHERE COALESCE(details ->> 'bank_name', details ->> 'bankName', details ->> 'bank', '') <> ''
      AND COALESCE(details ->> 'account_number', details ->> 'accountNumber', '') <> ''
      AND COALESCE(details ->> 'account_name', details ->> 'accountName', '') <> ''
)
INSERT INTO bank_accounts (
    payment_settings_id, business_id, bank_name, bank_code, account_number,
    account_name, is_default
)
SELECT
    payment_settings_id,
    business_id,
    LEFT(COALESCE(details ->> 'bank_name', details ->> 'bankName', details ->> 'bank'), 120),
    LEFT(COALESCE(details ->> 'bank_code', details ->> 'bankCode', ''), 40),
    LEFT(COALESCE(details ->> 'account_number', details ->> 'accountNumber'), 20),
    LEFT(COALESCE(details ->> 'account_name', details ->> 'accountName'), 180),
    position = 1
FROM ranked
WHERE position <= 3
ON CONFLICT DO NOTHING;

-- +goose Down

DROP TABLE IF EXISTS bank_accounts;
DROP TABLE IF EXISTS payconnect_connections;
DROP TABLE IF EXISTS payment_settings;
