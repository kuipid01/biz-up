-- +goose Up

CREATE TABLE IF NOT EXISTS country_pricing_profiles (
    country_code        VARCHAR(2)   PRIMARY KEY,
    country_name        VARCHAR(80)  NOT NULL,
    currency            VARCHAR(3)   NOT NULL,
    gdp_per_capita_usd  NUMERIC(12,2) NOT NULL DEFAULT 0 CHECK (gdp_per_capita_usd >= 0),
    active              BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

INSERT INTO country_pricing_profiles (country_code, country_name, currency, gdp_per_capita_usd)
VALUES
    ('GH', 'Ghana', 'GHS', 2230),
    ('NG', 'Nigeria', 'NGN', 1620),
    ('KE', 'Kenya', 'KES', 2100),
    ('ZA', 'South Africa', 'ZAR', 6000),
    ('EG', 'Egypt', 'EGP', 3500),
    ('MA', 'Morocco', 'MAD', 3800),
    ('TZ', 'Tanzania', 'TZS', 1200),
    ('UG', 'Uganda', 'UGX', 1000),
    ('RW', 'Rwanda', 'RWF', 1000),
    ('CI', 'Côte d''Ivoire', 'XOF', 2700),
    ('SN', 'Senegal', 'XOF', 1800),
    ('CM', 'Cameroon', 'XAF', 1700),
    ('ET', 'Ethiopia', 'ETB', 1300),
    ('ZM', 'Zambia', 'ZMW', 1300),
    ('BW', 'Botswana', 'BWP', 7000),
    ('MU', 'Mauritius', 'MUR', 11000)
ON CONFLICT (country_code) DO NOTHING;

-- Approximate NGN per one unit of the local currency. Admins can publish a
-- newer rate through the existing FX rate controls; the latest one wins.
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'GHS', 'NGN', 110000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'GHS' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'KES', 'NGN', 11500000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'KES' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'ZAR', 'NGN', 85000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'ZAR' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'EGP', 'NGN', 31000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'EGP' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'MAD', 'NGN', 160000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'MAD' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'TZS', 'NGN', 600000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'TZS' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'UGX', 'NGN', 420000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'UGX' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'RWF', 'NGN', 1100000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'RWF' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'XOF', 'NGN', 2500000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'XOF' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'XAF', 'NGN', 2500000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'XAF' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'ETB', 'NGN', 11500000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'ETB' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'ZMW', 'NGN', 55000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'ZMW' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'BWP', 'NGN', 110000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'BWP' AND quote_currency = 'NGN');
INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'MUR', 'NGN', 33000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'MUR' AND quote_currency = 'NGN');

-- +goose Down

DROP TABLE IF EXISTS country_pricing_profiles;
DELETE FROM fx_rates WHERE source = 'seed-2026-11';
