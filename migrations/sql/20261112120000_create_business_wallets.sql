-- +goose Up

-- One prepaid wallet per business, funded through Paystack. Carrier accounts are
-- prefunded by Biztika operations; delivery bookings debit this wallet.
CREATE TABLE IF NOT EXISTS business_wallets (
    id                          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id                 UUID         NOT NULL UNIQUE,
    currency                    VARCHAR(3)   NOT NULL DEFAULT 'NGN',
    balance_minor               BIGINT       NOT NULL DEFAULT 0 CHECK (balance_minor >= 0),
    low_balance_threshold_minor BIGINT       NOT NULL DEFAULT 0,
    version                     INTEGER      NOT NULL DEFAULT 1,
    created_at                  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at                  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS wallet_transactions (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    wallet_id           UUID         NOT NULL REFERENCES business_wallets (id) ON DELETE CASCADE,
    business_id         UUID         NOT NULL,
    kind                VARCHAR(32)  NOT NULL,
    direction           VARCHAR(8)   NOT NULL CHECK (direction IN ('credit', 'debit')),
    status              VARCHAR(20)  NOT NULL DEFAULT 'pending',
    amount_minor        BIGINT       NOT NULL CHECK (amount_minor > 0),
    balance_after_minor BIGINT,
    reference           VARCHAR(160) NOT NULL UNIQUE,
    provider            VARCHAR(32)  NOT NULL DEFAULT '',
    provider_reference  VARCHAR(160) NOT NULL DEFAULT '',
    description         TEXT         NOT NULL DEFAULT '',
    metadata            JSONB        NOT NULL DEFAULT '{}',
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    completed_at        TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_wallet_transactions_business ON wallet_transactions (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_wallet_transactions_pending  ON wallet_transactions (status) WHERE status = 'pending';

-- +goose Down

DROP TABLE IF EXISTS wallet_transactions;
DROP TABLE IF EXISTS business_wallets;
