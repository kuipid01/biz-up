-- +goose Up

ALTER TABLE analytics_ai_queries
    DROP CONSTRAINT IF EXISTS chk_analytics_ai_queries_status;

ALTER TABLE analytics_ai_queries
    ADD CONSTRAINT chk_analytics_ai_queries_status
    CHECK (status IN ('pending', 'completed', 'failed', 'cancelled'));

-- +goose Down

ALTER TABLE analytics_ai_queries
    DROP CONSTRAINT IF EXISTS chk_analytics_ai_queries_status;

ALTER TABLE analytics_ai_queries
    ADD CONSTRAINT chk_analytics_ai_queries_status
    CHECK (status IN ('pending', 'completed', 'failed'));
