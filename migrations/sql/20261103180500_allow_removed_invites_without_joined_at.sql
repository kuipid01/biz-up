-- +goose Up
ALTER TABLE business_members
    DROP CONSTRAINT business_members_joined_at;

ALTER TABLE business_members
    ADD CONSTRAINT business_members_joined_at CHECK (
        (status <> 'invited' OR joined_at IS NULL)
        AND (status NOT IN ('active', 'suspended') OR joined_at IS NOT NULL)
    );

-- +goose Down
ALTER TABLE business_members
    DROP CONSTRAINT business_members_joined_at;

ALTER TABLE business_members
    ADD CONSTRAINT business_members_joined_at CHECK (
        (status = 'invited' AND joined_at IS NULL)
        OR (status <> 'invited' AND joined_at IS NOT NULL)
    );
