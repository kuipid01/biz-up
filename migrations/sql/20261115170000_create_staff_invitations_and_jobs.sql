-- +goose Up

ALTER TABLE business_members
    ADD COLUMN IF NOT EXISTS permissions JSONB NOT NULL DEFAULT '[]',
    ADD COLUMN IF NOT EXISTS job_title VARCHAR(120) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS department VARCHAR(120) NOT NULL DEFAULT '';

ALTER TABLE business_members DROP CONSTRAINT IF EXISTS business_members_role;
ALTER TABLE business_members
    ADD CONSTRAINT business_members_role CHECK (
        role IN ('owner', 'admin', 'manager', 'sales', 'support', 'catalogue', 'finance', 'staff')
    );

CREATE TABLE IF NOT EXISTS staff_invitations (
    id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id   UUID         NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    email         VARCHAR(320) NOT NULL,
    first_name    VARCHAR(100) NOT NULL DEFAULT '',
    last_name     VARCHAR(100) NOT NULL DEFAULT '',
    role          VARCHAR(20)  NOT NULL DEFAULT 'staff',
    permissions   JSONB        NOT NULL DEFAULT '[]',
    job_title     VARCHAR(120) NOT NULL DEFAULT '',
    department    VARCHAR(120) NOT NULL DEFAULT '',
    token_hash    VARCHAR(64)  NOT NULL UNIQUE,
    status        VARCHAR(20)  NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'accepted', 'revoked', 'expired')),
    invited_by    UUID         NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at    TIMESTAMPTZ  NOT NULL,
    accepted_at   TIMESTAMPTZ,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_staff_invitations_business
    ON staff_invitations (business_id, status, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS uq_staff_invitations_pending_email
    ON staff_invitations (business_id, LOWER(email))
    WHERE status = 'pending';

CREATE TABLE IF NOT EXISTS jobs (
    id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id    UUID         NOT NULL REFERENCES businesses (id) ON DELETE CASCADE,
    title          VARCHAR(200) NOT NULL,
    description    TEXT         NOT NULL DEFAULT '',
    job_type       VARCHAR(40)  NOT NULL DEFAULT 'general',
    status         VARCHAR(20)  NOT NULL DEFAULT 'open'
        CHECK (status IN ('open', 'in_progress', 'blocked', 'completed', 'cancelled')),
    priority       VARCHAR(20)  NOT NULL DEFAULT 'normal'
        CHECK (priority IN ('low', 'normal', 'high', 'urgent')),
    assignee_id    UUID         REFERENCES users (id) ON DELETE SET NULL,
    created_by     UUID         REFERENCES users (id) ON DELETE SET NULL,
    related_type   VARCHAR(30)  NOT NULL DEFAULT '',
    related_id     UUID,
    due_at         TIMESTAMPTZ,
    completed_at   TIMESTAMPTZ,
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_jobs_business_status
    ON jobs (business_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_business_assignee
    ON jobs (business_id, assignee_id, status);

-- +goose Down

DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS staff_invitations;

ALTER TABLE business_members DROP CONSTRAINT IF EXISTS business_members_role;

DELETE FROM business_members WHERE role NOT IN ('owner', 'admin', 'manager', 'staff');

ALTER TABLE business_members
    ADD CONSTRAINT business_members_role CHECK (role IN ('owner', 'admin', 'manager', 'staff'));

ALTER TABLE business_members
    DROP COLUMN IF EXISTS department,
    DROP COLUMN IF EXISTS job_title,
    DROP COLUMN IF EXISTS permissions;
