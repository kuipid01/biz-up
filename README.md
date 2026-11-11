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

The API now provides tenant-protected category and product endpoints under
`/api/v1/businesses/{businessID}`. Creating a category publishes its first
attribute schema; changing its name or status does not mutate that schema.
Product writes validate JSONB attributes against their pinned schema and create
one or more purchasable variants with exact integer minor-unit prices.

Product and variant image uploads use `POST
/api/v1/businesses/{businessID}/uploads/images` with a multipart `file` field
(JPEG, PNG, GIF, or WebP, up to 5 MiB). Images are stored in DigitalOcean
Spaces and the response returns the public `url`, which is then saved in the
product or variant `images` array. Configure `DO_SPACES_KEY`,
`DO_SPACES_SECRET`, `DO_SPACES_REGION`, and `DO_SPACES_BUCKET`; optionally set
`DO_SPACES_ENDPOINT`, `DO_SPACES_CDN_ENDPOINT`, and `DO_SPACES_PREFIX`. The
bucket must permit public reads (`public-read` object ACLs), and its CORS
settings are not needed for simple image rendering.

CSV uploads use the merchant-supplied `mapping` JSON multipart field and are
stored privately under `IMPORT_STORAGE_DIR` (default `backend/var/imports`).
The import API stages and previews rows, records validation/duplicate errors,
requires explicit row approval, and commits only approved rows. Grouped rows
become one draft product with separate variants. Configure shared or
production storage outside the application using an appropriate private
storage adapter; local filesystem storage is intended for development and
single-host deployments.

Pricing creates a conservative default policy when a business is registered:
no discounts or negotiation, with the business currency and broad hard bounds.
Update it through the pricing policy endpoint before enabling negotiation.
Offer creation resolves the most specific reference price, intersects all
discount/minimum rules with business guardrails, persists an audit event, and
rejects an out-of-range suggestion. Money is stored as integer minor units;
the currency exponent and rounding convention must match the business's
currency.

The same migration creates the initial category/schema-version, product and
variant, provenance, product-import staging, customer preference, pricing,
negotiation, interaction, and recommendation tables. Product attributes,
import source rows/mappings, and bounded context use JSONB; identity, ownership,
SKU, lifecycle state, money, and relationships use relational columns and
constraints. Published schemas are referenced by version so new versions do
not rewrite old product data.

Category/product CRUD validates dynamic attributes against the product's pinned
schema version. CSV imports currently use merchant-confirmed mappings; AI
column detection is not integrated. Imports remain staged until a merchant
approves complete product groups, and committed products start as drafts.

Pricing-policy resolution and offer validation are implemented separately from
AI orchestration. The backend applies hard business limits, persists validated
offers and audit events, and does not let suggestions override policy.
Recommendation history and customer preference storage are present as data
models, but recommendation generation is not implemented.

New businesses receive a default pricing policy automatically. Businesses
created before pricing support must have an owner or administrator set their
policy before offers can be created. Never treat an AI suggestion as approval
to publish an import or communicate a price; the backend must validate and
persist those actions.

Use the model types in `internal/database/models`. Passwords must be hashed
before assigning `User.PasswordHash`; that field is omitted from JSON.
`User.BeforeSave` trims and lowercases email, and PostgreSQL independently
enforces normalized-email uniqueness.

## Email verification and password recovery

Password registration sends a six-digit, ten-minute email code. Accounts cannot
log in or receive an access token until `POST /api/v1/auth/verify-email`
confirms the code. Codes are stored as keyed hashes, expire after ten minutes,
and allow at most five guesses. A resend is available at
`POST /api/v1/auth/verify-email/resend`; resend requests are throttled to one
per minute per account.

Verification accepts `{"email":"user@example.com","code":"123456"}`.
Registration returns `email_verification_required` and the user, but no tokens.
After verification, sign in through the existing login endpoint.

Password recovery uses `POST /api/v1/auth/forgot-password` to request a code and
`POST /api/v1/auth/reset-password` to set a new password. The request endpoint
returns the same response whether or not an eligible account exists. A
successful password reset revokes all active sessions. Signed-in users can
change their password with `POST /api/v1/auth/change-password` and their
current password; that also revokes all sessions, including the current one.
All code-request endpoints use a generic response to avoid confirming account
existence.

The forgot-password endpoint accepts `{"email":"user@example.com"}`; reset
accepts `{"email":"user@example.com","code":"123456","new_password":"..."}`.
Change-password requires the bearer access token and accepts
`{"current_password":"...","new_password":"..."}`.

During development, `MAIL_PROVIDER=demo` is selected by default and no external
mail provider is called. The demo email, including its code, is written to the
backend log for local testing. Production defaults to Brevo and requires
`BREVO_API_KEY` and a verified sender address in `MAIL_FROM`; set
`MAIL_FROM_NAME` for the sender display name. The provider interface is in
`internal/platform/email`, so additional transactional mail providers can be
added without changing auth flows.

Apply the email challenge schema with `make migrate` before running the new
registration or recovery flows.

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
is created. A Google-only account can set a password through the verified-email
password recovery flow.

Apply the Google identity schema change with `make migrate` before enabling
Google sign-in. It permits a null password hash for Google-only users and stores
the unique Google subject; Google provider access tokens are not stored.# biz-up
# biz-up
