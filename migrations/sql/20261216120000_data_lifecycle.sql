-- +goose Up

-- Durable account/workspace lifecycle: exports, audit events, media cleanup
-- queue, and background processing fields for Meta deletion callbacks.

ALTER TABLE businesses
    ADD COLUMN IF NOT EXISTS deletion_disabled_channels jsonb NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE meta_data_deletion_requests
    ADD COLUMN IF NOT EXISTS provider_user_ciphertext text NOT NULL DEFAULT '';
ALTER TABLE meta_data_deletion_requests
    ADD COLUMN IF NOT EXISTS attempts integer NOT NULL DEFAULT 0;
ALTER TABLE meta_data_deletion_requests
    ADD COLUMN IF NOT EXISTS last_error text NOT NULL DEFAULT '';
ALTER TABLE meta_data_deletion_requests
    ADD COLUMN IF NOT EXISTS next_attempt_at timestamptz;
ALTER TABLE meta_data_deletion_requests
    ADD COLUMN IF NOT EXISTS processed_at timestamptz;

-- Only one in-flight request per hashed Meta user ID. Terminal rows may repeat
-- when a user reconnects after an earlier deletion.
CREATE UNIQUE INDEX IF NOT EXISTS uq_meta_data_deletion_requests_active_hash
    ON meta_data_deletion_requests (provider_user_hash)
    WHERE status IN ('received', 'processing');

CREATE INDEX IF NOT EXISTS idx_meta_data_deletion_requests_due
    ON meta_data_deletion_requests (status, next_attempt_at);

CREATE TABLE IF NOT EXISTS workspace_exports (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id     uuid NOT NULL REFERENCES businesses (id) ON UPDATE CASCADE ON DELETE CASCADE,
    requested_by    uuid,
    status          varchar(20) NOT NULL DEFAULT 'pending',
    format          varchar(10) NOT NULL DEFAULT 'zip',
    file_path       text NOT NULL DEFAULT '',
    file_size       bigint NOT NULL DEFAULT 0,
    error           text NOT NULL DEFAULT '',
    expires_at      timestamptz,
    completed_at    timestamptz,
    downloaded_at   timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT workspace_exports_status
        CHECK (status IN ('pending', 'processing', 'completed', 'failed', 'expired')),
    CONSTRAINT workspace_exports_format
        CHECK (format IN ('zip'))
);

CREATE INDEX IF NOT EXISTS idx_workspace_exports_business
    ON workspace_exports (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workspace_exports_status
    ON workspace_exports (status, created_at);

CREATE TABLE IF NOT EXISTS data_lifecycle_events (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id   uuid,
    actor_user_id uuid,
    actor_type    varchar(20) NOT NULL DEFAULT 'system',
    event_type    varchar(60) NOT NULL,
    target_type   varchar(40) NOT NULL DEFAULT '',
    target_id     varchar(80) NOT NULL DEFAULT '',
    metadata      jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_data_lifecycle_events_business
    ON data_lifecycle_events (business_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_data_lifecycle_events_event_type
    ON data_lifecycle_events (event_type, created_at DESC);

CREATE TABLE IF NOT EXISTS media_cleanup_jobs (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id     uuid,
    customer_id     uuid,
    urls            jsonb NOT NULL DEFAULT '[]'::jsonb,
    status          varchar(20) NOT NULL DEFAULT 'pending',
    attempts        integer NOT NULL DEFAULT 0,
    last_error      text NOT NULL DEFAULT '',
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT media_cleanup_jobs_status
        CHECK (status IN ('pending', 'completed', 'failed'))
);

CREATE INDEX IF NOT EXISTS idx_media_cleanup_jobs_due
    ON media_cleanup_jobs (status, next_attempt_at);

-- +goose Down

DROP INDEX IF EXISTS idx_media_cleanup_jobs_due;
DROP TABLE IF EXISTS media_cleanup_jobs;

DROP INDEX IF EXISTS idx_data_lifecycle_events_event_type;
DROP INDEX IF EXISTS idx_data_lifecycle_events_business;
DROP TABLE IF EXISTS data_lifecycle_events;

DROP INDEX IF EXISTS idx_workspace_exports_status;
DROP INDEX IF EXISTS idx_workspace_exports_business;
DROP TABLE IF EXISTS workspace_exports;

DROP INDEX IF EXISTS idx_meta_data_deletion_requests_due;
DROP INDEX IF EXISTS uq_meta_data_deletion_requests_active_hash;

ALTER TABLE meta_data_deletion_requests DROP COLUMN IF EXISTS processed_at;
ALTER TABLE meta_data_deletion_requests DROP COLUMN IF EXISTS next_attempt_at;
ALTER TABLE meta_data_deletion_requests DROP COLUMN IF EXISTS last_error;
ALTER TABLE meta_data_deletion_requests DROP COLUMN IF EXISTS attempts;
ALTER TABLE meta_data_deletion_requests DROP COLUMN IF EXISTS provider_user_ciphertext;

ALTER TABLE businesses DROP COLUMN IF EXISTS deletion_disabled_channels;
