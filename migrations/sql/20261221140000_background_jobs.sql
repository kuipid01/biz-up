-- +goose Up
CREATE TABLE IF NOT EXISTS background_jobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    source_event_id UUID REFERENCES automation_events (id) ON UPDATE CASCADE ON DELETE CASCADE,
    kind VARCHAR(100) NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}',
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    idempotency_key VARCHAR(255) NOT NULL UNIQUE,
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    run_after TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_at TIMESTAMPTZ,
    locked_by VARCHAR(255) NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT background_jobs_status CHECK (status IN ('pending', 'running', 'completed', 'dead'))
);

CREATE INDEX IF NOT EXISTS idx_background_jobs_ready
    ON background_jobs (status, run_after, created_at);
CREATE INDEX IF NOT EXISTS idx_background_jobs_source_event
    ON background_jobs (source_event_id);
CREATE INDEX IF NOT EXISTS idx_background_jobs_lease
    ON background_jobs (status, lease_expires_at);

-- +goose Down
DROP INDEX IF EXISTS idx_background_jobs_lease;
DROP INDEX IF EXISTS idx_background_jobs_source_event;
DROP INDEX IF EXISTS idx_background_jobs_ready;
DROP TABLE IF EXISTS background_jobs;
