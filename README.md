# Backend database

Start PostgreSQL from the repository root with `docker compose up -d postgres`.
From this directory, apply pending Goose migrations with `make migrate` and
check migration status with `make migrate-status`. `make migrate-down` rolls
back the latest migration. Migration files are validated with
`make migrate-validate` (install the CLI first with `make install-goose` if
needed).

The initial migration creates:

- `users`, with UUID primary keys, a normalized unique email, a password hash,
  email verification time, timestamps, and soft deletion.
- `businesses`, separate from their users, with country, currency, and status.
- `business_members`, the many-to-many user/business join table with a role,
  membership status, joined time, foreign keys, and one membership per
  user/business pair.

The catalogue migration adds a JSONB `businesses.metadata` object for optional
business details that do not belong in fixed columns (for example a website,
logo reference, or business-specific settings). Keep frequently queried or
constrained data in columns and related tables, not in this object. The create
business API accepts an optional JSON object up to 32 KiB and returns it as
`metadata`.

The same migration creates the initial category/schema-version, product and
variant, provenance, product-import staging, customer preference, pricing,
negotiation, interaction, and recommendation tables. Product attributes,
import source rows/mappings, and bounded context use JSONB; identity, ownership,
SKU, lifecycle state, money, and relationships use relational columns and
constraints. Published schemas are referenced by version so new versions do
not rewrite old product data.

These are database/domain foundations only. Product attribute validation,
import processing and merchant approval workflows, pricing resolution and
negotiation endpoints, and recommendation services are not implemented yet.
The tables alone must not be treated as permission to publish AI-generated
catalogue rows or communicate unvalidated prices.

Use the model types in `internal/database/models`. Passwords must be hashed
before assigning `User.PasswordHash`; that field is omitted from JSON.
`User.BeforeSave` trims and lowercases email, and PostgreSQL independently
enforces normalized-email uniqueness.

## Google sign-in

Google sign-in is optional. To enable it, create an OAuth 2.0 client ID of type
**Web application** in Google Cloud Console, add
`http://localhost:8080/api/v1/auth/google/callback` as an authorized redirect
URI for local development (use your deployed HTTPS callback URI in production),
and set `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, and `GOOGLE_REDIRECT_URL` in
the backend environment. The redirect URI must exactly match the one configured
in Google Cloud Console. Restart the API after configuring these values.

Start sign-in at `GET /api/v1/auth/google`; Google returns to
`GET /api/v1/auth/google/callback`. The callback returns the same JSON token
response as password sign-in. Google accounts must have a verified email. On
the first Google sign-in, a verified email that matches an existing BizUp
account is automatically linked to that account; otherwise a Google-only user
is created. A Google-only account can sign in with Google; password setup and
account recovery are not part of this sign-in flow.

Apply the Google identity schema change with `make migrate` before enabling
Google sign-in. It permits a null password hash for Google-only users and stores
the unique Google subject; Google provider access tokens are not stored.# biz-up
# biz-up
