-- +goose Up

-- Subscriptions belong to the account that owns the workspace. The workspace
-- remains the billing source (its wallet pays renewals), but switching between
-- workspaces no longer creates a separate subscription gate.
ALTER TABLE business_subscriptions
    ADD COLUMN IF NOT EXISTS user_id UUID REFERENCES users (id) ON DELETE CASCADE;

UPDATE business_subscriptions AS sub
SET user_id = owner.user_id
FROM business_members AS owner
WHERE owner.business_id = sub.business_id
  AND owner.role = 'owner'
  AND owner.status = 'active'
  AND owner.joined_at IS NOT NULL
  AND sub.user_id IS NULL;

-- If historical data has more than one live subscription for the same owner,
-- keep the newest one live and close the rest before enforcing one per account.
WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY created_at DESC, id DESC) AS position
    FROM business_subscriptions
    WHERE user_id IS NOT NULL
      AND status IN ('trialing', 'active', 'past_due', 'suspended')
)
UPDATE business_subscriptions AS sub
SET status = 'cancelled',
    cancelled_at = NOW(),
    updated_at = NOW()
FROM ranked
WHERE ranked.id = sub.id
  AND ranked.position > 1;

DROP INDEX IF EXISTS uq_business_subscriptions_live;

CREATE UNIQUE INDEX IF NOT EXISTS uq_business_subscriptions_user_live
    ON business_subscriptions (user_id)
    WHERE user_id IS NOT NULL
      AND status IN ('trialing', 'active', 'past_due', 'suspended');

CREATE INDEX IF NOT EXISTS idx_business_subscriptions_business
    ON business_subscriptions (business_id, created_at DESC);

INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'workspaces', '{"limit": 1}'::jsonb FROM subscription_plans WHERE slug = 'starter'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;

INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'workspaces', '{"limit": 3}'::jsonb FROM subscription_plans WHERE slug = 'growth'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;

INSERT INTO plan_entitlements (plan_id, entitlement_key, entitlement_value)
SELECT id, 'workspaces', '{"limit": 10}'::jsonb FROM subscription_plans WHERE slug = 'business'
ON CONFLICT (plan_id, entitlement_key) DO NOTHING;

-- +goose Down

DELETE FROM plan_entitlements
WHERE entitlement_key = 'workspaces'
  AND plan_id IN (SELECT id FROM subscription_plans WHERE slug IN ('starter', 'growth', 'business'));

DROP INDEX IF EXISTS uq_business_subscriptions_user_live;

CREATE UNIQUE INDEX IF NOT EXISTS uq_business_subscriptions_live
    ON business_subscriptions (business_id)
    WHERE status IN ('trialing', 'active', 'past_due', 'suspended');

ALTER TABLE business_subscriptions
    DROP COLUMN IF EXISTS user_id;
