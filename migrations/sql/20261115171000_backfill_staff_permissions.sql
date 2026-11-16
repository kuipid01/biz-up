-- +goose Up
UPDATE business_members
SET permissions = CASE role
    WHEN 'owner' THEN '["dashboard","orders","customers","products","inbox","automations","billing","staff","jobs","reports","settings"]'::jsonb
    WHEN 'admin' THEN '["dashboard","orders","customers","products","inbox","automations","billing","staff","jobs","reports","settings"]'::jsonb
    WHEN 'manager' THEN '["dashboard","orders","customers","products","inbox","automations","jobs","reports"]'::jsonb
    WHEN 'sales' THEN '["dashboard","orders","customers","jobs"]'::jsonb
    WHEN 'support' THEN '["dashboard","orders","customers","inbox","jobs"]'::jsonb
    WHEN 'catalogue' THEN '["dashboard","products","jobs"]'::jsonb
    WHEN 'finance' THEN '["dashboard","billing","reports","jobs"]'::jsonb
    ELSE '["dashboard","orders","customers","inbox","jobs"]'::jsonb
END
WHERE permissions = '[]'::jsonb;

-- +goose Down
-- Permissions are additive; there is no safe way to identify which rows were
-- backfilled, so the down migration leaves them in place.
