-- +goose Up

-- Brevo authenticates a domain for the whole account, so its "authenticated"
-- flag cannot say which business owns the domain. Each claim carries its own
-- TXT challenge; only somebody with control of the domain's DNS can publish it.
ALTER TABLE email_sender_domains
    ADD COLUMN IF NOT EXISTS challenge_token VARCHAR(80) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS challenge_verified BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS provider_authenticated BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE email_sender_domains
SET challenge_token = 'bizup-verify=' || replace(gen_random_uuid()::text, '-', '')
WHERE challenge_token = '';

-- Claims authenticated before the challenge existed were verified while no
-- ownership record was required. Marking them unverified would both misreport
-- them and leave them stuck as pending forever, so they are grandfathered.
UPDATE email_sender_domains
SET challenge_verified = TRUE,
    provider_authenticated = TRUE
WHERE status = 'authenticated';

-- +goose Down

ALTER TABLE email_sender_domains
    DROP COLUMN IF EXISTS provider_authenticated,
    DROP COLUMN IF EXISTS challenge_verified,
    DROP COLUMN IF EXISTS challenge_token;
