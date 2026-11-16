-- +goose Up

INSERT INTO country_pricing_profiles (country_code, country_name, currency, gdp_per_capita_usd)
VALUES ('US', 'United States', 'USD', 82000)
ON CONFLICT (country_code) DO NOTHING;

INSERT INTO fx_rates (base_currency, quote_currency, rate_nanos, source)
SELECT 'USD', 'NGN', 1500000000000, 'seed-2026-11'
WHERE NOT EXISTS (SELECT 1 FROM fx_rates WHERE base_currency = 'USD' AND quote_currency = 'NGN');

-- +goose Down

DELETE FROM fx_rates WHERE base_currency = 'USD' AND source = 'seed-2026-11';
DELETE FROM country_pricing_profiles WHERE country_code = 'US';
