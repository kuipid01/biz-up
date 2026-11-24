-- +goose Up
-- Preserve the originating HTTP request when an outbox event is processed
-- asynchronously. trace_id is the end-to-end identifier; request_id is kept
-- separately so an event can be traced back to its API call.
ALTER TABLE automation_events
    ADD COLUMN IF NOT EXISTS trace_id varchar(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS request_id varchar(64) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_automation_events_trace_id
    ON automation_events (trace_id);

-- +goose Down
DROP INDEX IF EXISTS idx_automation_events_trace_id;

ALTER TABLE automation_events
    DROP COLUMN IF EXISTS request_id,
    DROP COLUMN IF EXISTS trace_id;
