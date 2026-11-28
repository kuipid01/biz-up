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
(JPEG, PNG, GIF, or WebP, up to 5 MiB). Video uploads use `POST
/api/v1/businesses/{businessID}/uploads/videos` with MP4, WebM, or MOV files up
to 100 MiB. Both endpoints return the public `url` and `media_type`.
Product and variant records store up to 12 image URLs in `images` and up to four
video URLs in `videos`.

`MEDIA_PROVIDER` defaults to `cloudinary`. Configure `CLOUDINARY_CLOUD_NAME`,
`CLOUDINARY_API_KEY`, and `CLOUDINARY_API_SECRET`; uploads are signed server-side
with a timestamp and scoped under `CLOUDINARY_FOLDER` (default `biztika`). Image
and video assets use Cloudinary's corresponding resource type. DigitalOcean
Spaces remains in the codebase as a legacy adapter but is never selected
implicitly: set `MEDIA_PROVIDER=spaces` to use it. Without provider credentials,
uploads return `503` and the rest of the API continues to run.

## AI product drafts

`POST /api/v1/businesses/{businessID}/products/draft` turns a merchant's
natural-language description into the fields the product wizard edits:

```json
{
  "prompt": "White linen shirt, sizes S to XL, in white and navy, 15k",
  "categories": ["Menswear", "Womenswear"],
  "currency": "NGN"
}
```

The response is `{title, description, category, price, options[]}`, where
`price` is in major currency units and each option is `{name, values[]}`. The
server validates and normalizes the model output before returning it. The
route requires business membership and never writes a product by itself; the
merchant still reviews the draft and submits the normal create-product request.

Set `GEMINI_API_KEY` to enable the Gemini adapter. `GEMINI_MODEL` defaults to
`gemini-3.8-flash`, and `GEMINI_BASE_URL` defaults to the public Gemini API.
When no key is configured the endpoint returns `503`; the frontend then uses
its small local parser and tells the merchant that AI was unavailable. The
provider-neutral interface lives in `internal/platform/ai`; the product-specific
schema, prompt, and normalization live in
`internal/modules/catalogue/service/drafter.go`, so another model can be added
as an adapter without changing the product endpoint.

CSV column mapping uses the same harness. `POST
/api/v1/businesses/{businessID}/imports/suggest-mapping` accepts a multipart
`file` and a `category_id`, reads only the headers and a few sample rows, and
returns `{headers, sample_rows, attributes, mapping, source, notice}`. The
mapping covers title, description, SKU, price, barcode, grouping, category
schema attributes, and variant option columns. Gemini is used when configured;
otherwise the importer falls back to common header names such as `Name`,
`Variant SKU`, and `Handle`. The merchant reviews the mapping in the import
modal before any rows are staged, approved, or committed.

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
backend log for local testing. To deliver real mail locally, including workflow
`Send email` nodes, set `MAIL_PROVIDER=brevo`, `BREVO_API_KEY`, and a verified
sender address in `MAIL_FROM` (or `BREVO_SENDER_EMAIL`/`BREVO_SENDER`); set
`MAIL_FROM_NAME` for the sender display name. Brevo is also the production
default and requires the same values. `MAIL_SEND_LIVE` defaults to `true`; set it
to `false` to keep the configured provider but print every message to the
console instead of delivering it. The provider interface is in
`internal/platform/email`, so additional transactional mail providers can be
added without changing auth or workflow flows.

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
response as password sign-in, or, when started with an allowed `redirect`
target, redirects to that app route with the session tokens in the fragment.
Google accounts must have a verified email. On the first Google sign-in, a
verified email that matches an existing Biztika account is automatically linked
to that account; otherwise a Google-only user is created. A Google-only account
can set a password through the verified-email password recovery flow.

Apply the Google identity schema change with `make migrate` before enabling
Google sign-in. It permits a null password hash for Google-only users and stores
the unique Google subject; Google provider access tokens are not stored.# biztika
# biztika

## Workflow automation engine

Graph workflows live under `/api/v1/businesses/{businessID}/automations/workflows`.
The engine persists an editable draft and immutable published versions, validates graphs
server-side with structured node-level errors, and executes them from order lifecycle
events (`order.created`, `order.paid`, `order.cancelled`, `order.shipped`,
`order.delivered`). `payment.successful` remains a legacy trigger alias but is
not emitted, so a payment cannot start the same workflow twice.

Events are written to the `automation_events` outbox in the orders service after the order
transaction commits. An in-process dispatcher polls every two seconds with
`FOR UPDATE SKIP LOCKED`; the unique `(event_id, workflow_id)` index makes duplicate events
idempotent. Riders (`automation_riders`) and provider connections
(`automation_providers`) are business-scoped. Shipping zones reuse the existing
`shipping_zones`/`shipping_rates` API. `POST /workflows/:id/test` uses safe dependencies
and performs no external side effects.

Delivery providers run through adapters: `shipbubble` uses the live rates and shipping
label API (with a wallet-balance credential check and per-business credentials) and
`biztika` quotes and books your own riders. Quote and booking remain separate operations.
GIG and Kwik have no adapter and are rejected at connect time. Email notifications use
the platform mail sender. See
`docs/automation-architecture.md`, `docs/automation-api-contracts.md`, and
`docs/automation-end-to-end-verification.md`.

## Delivery wallet and funding

Businesses have a prepaid delivery wallet (`business_wallets`) with an append-only
ledger (`wallet_transactions`). Card funding uses Paystack: `POST
/businesses/:id/wallet/fund` creates a pending intent and returns an authorization URL;
the wallet is credited only after `/wallet/fund/verify` or a signature-checked
`/webhooks/paystack` charge. The minimum top-up defaults to ₦1,000
(`WALLET_MIN_FUNDING_MINOR`). A successful top-up emails `WALLET_ALERT_EMAIL` so
operations can prefund the carrier account.

Carrier bookings require the wallet to cover the quote before a label is requested, then
debit the final carrier fee once per provider order id. The provider catalogue
(`/automations/providers/catalogue`) lists carriers by country and distinguishes
adapter-ready providers from carriers that are only planned. See
`docs/wallet-and-provider-rollout.md`.
