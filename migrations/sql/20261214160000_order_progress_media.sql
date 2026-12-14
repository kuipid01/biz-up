-- +goose Up

-- Store progress media (photos and videos of the work) shown on the customer
-- order page. The file itself lives on the media store; this row only keeps
-- the link, the kind and an optional note.
CREATE TABLE IF NOT EXISTS order_progress_media (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL,
    order_id   UUID NOT NULL,
    kind       VARCHAR(16) NOT NULL DEFAULT 'image',
    url        TEXT NOT NULL,
    caption    VARCHAR(255) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS order_progress_media_order_idx
    ON order_progress_media (business_id, order_id, created_at);

-- +goose Down

DROP TABLE IF EXISTS order_progress_media;
