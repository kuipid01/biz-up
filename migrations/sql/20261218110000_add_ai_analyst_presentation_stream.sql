-- +goose Up

ALTER TABLE analytics_ai_queries
    ADD COLUMN IF NOT EXISTS request_id uuid,
    ADD COLUMN IF NOT EXISTS request_hash char(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS status varchar(16) NOT NULL DEFAULT 'completed',
    ADD COLUMN IF NOT EXISTS error_message text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS event_sequence bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();

ALTER TABLE analytics_ai_queries
    ADD CONSTRAINT chk_analytics_ai_queries_status
    CHECK (status IN ('pending', 'completed', 'failed'));

CREATE UNIQUE INDEX IF NOT EXISTS uq_analytics_ai_queries_request
    ON analytics_ai_queries (business_id, user_id, request_id);

CREATE TABLE IF NOT EXISTS analytics_ai_query_events (
    query_id uuid NOT NULL REFERENCES analytics_ai_queries (id) ON DELETE CASCADE,
    sequence bigint NOT NULL CHECK (sequence > 0),
    event_type varchar(40) NOT NULL,
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    completed boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (query_id, sequence)
);

-- +goose Down
DROP TABLE IF EXISTS analytics_ai_query_events;
DROP INDEX IF EXISTS uq_analytics_ai_queries_request;
ALTER TABLE analytics_ai_queries
    DROP CONSTRAINT IF EXISTS chk_analytics_ai_queries_status,
    DROP COLUMN IF EXISTS event_sequence,
    DROP COLUMN IF EXISTS error_message,
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS request_hash,
    DROP COLUMN IF EXISTS request_id,
    DROP COLUMN IF EXISTS updated_at;
