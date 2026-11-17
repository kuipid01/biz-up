-- +goose Up

ALTER TABLE users ALTER COLUMN password_hash DROP NOT NULL;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_password_hash_not_empty;
ALTER TABLE users ADD CONSTRAINT users_password_hash_not_empty CHECK (
    password_hash IS NULL OR password_hash <> ''
);

DROP INDEX IF EXISTS idx_users_email_unique;
CREATE UNIQUE INDEX idx_users_email_unique ON users (email) WHERE deleted_at IS NULL;

ALTER TABLE business_members
    ADD COLUMN IF NOT EXISTS invited_by UUID REFERENCES users (id) ON UPDATE CASCADE ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS business_invitations (
    id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id   UUID         NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    user_id       UUID         NOT NULL REFERENCES users (id) ON UPDATE CASCADE ON DELETE CASCADE,
    token_hash    CHAR(64)     NOT NULL,
    role          VARCHAR(20)  NOT NULL,
    permissions   JSONB        NOT NULL DEFAULT '[]',
    status        VARCHAR(20)  NOT NULL DEFAULT 'pending',
    expires_at    TIMESTAMPTZ  NOT NULL,
    invited_by    UUID         NOT NULL REFERENCES users (id) ON UPDATE CASCADE ON DELETE CASCADE,
    accepted_at   TIMESTAMPTZ,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT business_invitations_status CHECK (status IN ('pending', 'accepted', 'revoked', 'expired')),
    CONSTRAINT business_invitations_role CHECK (role IN ('owner', 'admin', 'manager', 'sales', 'support', 'catalogue', 'finance', 'staff')),
    CONSTRAINT business_invitations_token_hash_unique UNIQUE (token_hash)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_business_invitations_pending
    ON business_invitations (business_id, user_id)
    WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_business_invitations_business
    ON business_invitations (business_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_business_invitations_user
    ON business_invitations (user_id, status, created_at DESC);

CREATE TABLE IF NOT EXISTS audit_events (
    id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id    UUID         NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    actor_user_id  UUID         REFERENCES users (id) ON UPDATE CASCADE ON DELETE SET NULL,
    target_user_id UUID         REFERENCES users (id) ON UPDATE CASCADE ON DELETE SET NULL,
    action         VARCHAR(80)  NOT NULL,
    metadata       JSONB        NOT NULL DEFAULT '{}',
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_events_business
    ON audit_events (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_events_target
    ON audit_events (target_user_id, created_at DESC);

-- The early staff module stored invitation rows without a user row. Resolve or
-- create stubs for those invitations, then copy them into the canonical table.
INSERT INTO users (first_name, last_name, email, password_hash, email_verified_at)
SELECT DISTINCT ON (lower(si.email))
       COALESCE(NULLIF(btrim(si.first_name), ''), 'Invited'),
       COALESCE(NULLIF(btrim(si.last_name), ''), 'Member'),
       lower(btrim(si.email)), NULL, NULL
FROM staff_invitations si
WHERE si.status = 'pending'
  AND si.expires_at > NOW()
  AND NOT EXISTS (
      SELECT 1 FROM users u WHERE u.email = lower(btrim(si.email)) AND u.deleted_at IS NULL
  )
ORDER BY lower(si.email), si.created_at ASC
ON CONFLICT DO NOTHING;

INSERT INTO business_invitations (
    business_id, user_id, token_hash, role, permissions, status,
    expires_at, invited_by, accepted_at, created_at, updated_at
)
SELECT si.business_id, u.id, si.token_hash, si.role, si.permissions,
       CASE WHEN si.status = 'accepted' THEN 'accepted' ELSE si.status END,
       si.expires_at, si.invited_by, si.accepted_at, si.created_at, si.updated_at
FROM staff_invitations si
JOIN users u ON u.email = lower(btrim(si.email)) AND u.deleted_at IS NULL
WHERE si.status IN ('pending', 'accepted', 'revoked')
ON CONFLICT (token_hash) DO NOTHING;

UPDATE business_members bm
SET role = 'owner', invited_by = NULL, permissions = bm.permissions, updated_at = NOW()
WHERE bm.status = 'active'
  AND bm.role <> 'owner'
  AND EXISTS (
      SELECT 1 FROM business_members only_member
      WHERE only_member.business_id = bm.business_id
      GROUP BY only_member.business_id
      HAVING COUNT(*) = 1
  )
  AND NOT EXISTS (
      SELECT 1 FROM business_members owner_member
      WHERE owner_member.business_id = bm.business_id
        AND owner_member.role = 'owner'
        AND owner_member.status = 'active'
  );

-- +goose StatementBegin
DO $$
DECLARE missing INTEGER;
BEGIN
    SELECT COUNT(*) INTO missing
    FROM businesses b
    WHERE b.deleted_at IS NULL
      AND NOT EXISTS (
          SELECT 1 FROM business_members bm
          WHERE bm.business_id = b.id AND bm.role = 'owner' AND bm.status = 'active'
      );
    IF missing > 0 THEN
        RAISE NOTICE '% business(es) have no active owner membership; ownership was not invented', missing;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down

DROP TABLE IF EXISTS audit_events;
DROP TABLE IF EXISTS business_invitations;
ALTER TABLE business_members
    DROP COLUMN IF EXISTS last_used_at,
    DROP COLUMN IF EXISTS invited_by;

DROP INDEX IF EXISTS idx_users_email_unique;
CREATE UNIQUE INDEX idx_users_email_unique ON users (email);

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_password_hash_not_empty;
UPDATE users SET password_hash = '!' WHERE password_hash IS NULL;
ALTER TABLE users ALTER COLUMN password_hash SET NOT NULL;
ALTER TABLE users ADD CONSTRAINT users_password_hash_not_empty CHECK (password_hash <> '');
