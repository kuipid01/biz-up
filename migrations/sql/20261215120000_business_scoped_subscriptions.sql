-- +goose Up

-- Subscriptions belong to a business, not to a user account. An owner who runs
-- several businesses keeps an independent plan for each one, and a staff
-- member's own business plan never affects another business they work in.
-- Replace the per-user live-subscription index with a per-business index.
DROP INDEX IF EXISTS uq_business_subscriptions_user_live;
DROP INDEX IF EXISTS uq_business_subscriptions_live;

-- Safety for historical data: keep only the newest live subscription per
-- business before enforcing the unique index.
WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (PARTITION BY business_id ORDER BY created_at DESC, id DESC) AS position
    FROM business_subscriptions
    WHERE status IN ('trialing', 'active', 'past_due', 'suspended')
)
UPDATE business_subscriptions AS sub
SET status = 'cancelled',
    cancelled_at = NOW(),
    updated_at = NOW()
FROM ranked
WHERE ranked.id = sub.id
  AND ranked.position > 1;

CREATE UNIQUE INDEX IF NOT EXISTS uq_business_subscriptions_business_live
    ON business_subscriptions (business_id)
    WHERE status IN ('trialing', 'active', 'past_due', 'suspended');

CREATE INDEX IF NOT EXISTS idx_business_subscriptions_business
    ON business_subscriptions (business_id, created_at DESC);

-- +goose Down

DROP INDEX IF EXISTS uq_business_subscriptions_business_live;

CREATE UNIQUE INDEX IF NOT EXISTS uq_business_subscriptions_user_live
    ON business_subscriptions (user_id)
    WHERE user_id IS NOT NULL
      AND status IN ('trialing', 'active', 'past_due', 'suspended');

CREATE INDEX IF NOT EXISTS idx_business_subscriptions_business
    ON business_subscriptions (business_id, created_at DESC);
