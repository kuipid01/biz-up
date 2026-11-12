-- +goose Up

-- Customer tags used by workflow actions.
ALTER TABLE customers ADD COLUMN IF NOT EXISTS tags JSONB NOT NULL DEFAULT '[]';

-- ─── Graph workflows ─────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS automation_workflows (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id       UUID         NOT NULL,
    name              VARCHAR(180) NOT NULL,
    description       TEXT         NOT NULL DEFAULT '',
    status            VARCHAR(32)  NOT NULL DEFAULT 'draft',
    category          VARCHAR(64)  NOT NULL DEFAULT 'general',
    draft_graph       JSONB        NOT NULL DEFAULT '{"nodes":[],"edges":[]}',
    version           INTEGER      NOT NULL DEFAULT 1,
    published_version INTEGER      NOT NULL DEFAULT 0,
    published_graph   JSONB        NOT NULL DEFAULT '{"nodes":[],"edges":[]}',
    last_run_at       TIMESTAMPTZ,
    execution_count   BIGINT       NOT NULL DEFAULT 0,
    created_by        UUID,
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deleted_at        TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_automation_workflows_business ON automation_workflows (business_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_automation_workflows_status   ON automation_workflows (business_id, status) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS automation_workflow_versions (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workflow_id UUID        NOT NULL REFERENCES automation_workflows (id) ON DELETE CASCADE,
    business_id UUID        NOT NULL,
    version     INTEGER     NOT NULL,
    graph       JSONB       NOT NULL,
    created_by  UUID,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workflow_id, version)
);

CREATE INDEX IF NOT EXISTS idx_automation_workflow_versions_business ON automation_workflow_versions (business_id);

-- ─── Riders ──────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS automation_riders (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id  UUID         NOT NULL,
    name         VARCHAR(120) NOT NULL,
    phone        VARCHAR(40)  NOT NULL DEFAULT '',
    email        VARCHAR(255) NOT NULL DEFAULT '',
    zone_ids     JSONB        NOT NULL DEFAULT '[]',
    zones        JSONB        NOT NULL DEFAULT '[]',
    fee_minor    BIGINT       NOT NULL DEFAULT 0,
    channel      VARCHAR(20)  NOT NULL DEFAULT 'whatsapp',
    is_active    BOOLEAN      NOT NULL DEFAULT TRUE,
    is_available BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deleted_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_automation_riders_business ON automation_riders (business_id) WHERE deleted_at IS NULL;

-- ─── External delivery providers ─────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS automation_providers (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id    UUID        NOT NULL,
    slug           VARCHAR(64) NOT NULL,
    name           VARCHAR(120) NOT NULL,
    is_connected   BOOLEAN     NOT NULL DEFAULT FALSE,
    config         JSONB       NOT NULL DEFAULT '{}',
    last_tested_at TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (business_id, slug)
);

-- ─── Event outbox ────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS automation_events (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id  UUID        NOT NULL,
    event_type   VARCHAR(64) NOT NULL,
    payload      JSONB       NOT NULL DEFAULT '{}',
    dedupe_key   VARCHAR(255) NOT NULL,
    status       VARCHAR(20) NOT NULL DEFAULT 'pending',
    attempts     INTEGER     NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processed_at TIMESTAMPTZ,
    last_error   TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (dedupe_key)
);

CREATE INDEX IF NOT EXISTS idx_automation_events_pending ON automation_events (status, available_at);

-- ─── Executions ──────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS automation_executions (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id      UUID        NOT NULL,
    workflow_id      UUID        NOT NULL REFERENCES automation_workflows (id) ON DELETE CASCADE,
    workflow_version INTEGER     NOT NULL,
    event_id         UUID,
    trigger_type     VARCHAR(64) NOT NULL DEFAULT '',
    status           VARCHAR(20) NOT NULL DEFAULT 'pending',
    mode             VARCHAR(20) NOT NULL DEFAULT 'live',
    context          JSONB       NOT NULL DEFAULT '{}',
    error            TEXT        NOT NULL DEFAULT '',
    correlation_id   VARCHAR(64) NOT NULL DEFAULT '',
    started_at       TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (event_id, workflow_id)
);

CREATE INDEX IF NOT EXISTS idx_automation_executions_business ON automation_executions (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_automation_executions_workflow ON automation_executions (workflow_id, created_at DESC);

CREATE TABLE IF NOT EXISTS automation_node_executions (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    execution_id UUID        NOT NULL REFERENCES automation_executions (id) ON DELETE CASCADE,
    business_id  UUID        NOT NULL,
    node_id      VARCHAR(120) NOT NULL,
    node_type    VARCHAR(80)  NOT NULL,
    status       VARCHAR(20)  NOT NULL DEFAULT 'pending',
    branch       VARCHAR(20)  NOT NULL DEFAULT '',
    input        JSONB        NOT NULL DEFAULT '{}',
    output       JSONB        NOT NULL DEFAULT '{}',
    error        TEXT         NOT NULL DEFAULT '',
    attempt      INTEGER      NOT NULL DEFAULT 1,
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_automation_node_executions_execution ON automation_node_executions (execution_id, started_at);

-- +goose Down

ALTER TABLE customers DROP COLUMN IF EXISTS tags;

DROP TABLE IF EXISTS automation_node_executions;
DROP TABLE IF EXISTS automation_executions;
DROP TABLE IF EXISTS automation_events;
DROP TABLE IF EXISTS automation_providers;
DROP TABLE IF EXISTS automation_riders;
DROP TABLE IF EXISTS automation_workflow_versions;
DROP TABLE IF EXISTS automation_workflows;
