# Omid Booking Backend

Production-minded Go backend for a smart local service booking marketplace. It connects customers with appointment-based local businesses such as barbers, salons, clinics, consultants, and trainers.

## Architecture

The project follows a clean DDD-style layout:

- `cmd/api`: service entrypoint and dependency wiring.
- `internal/domain`: framework-free entities, repository contracts, and domain policies. Commercial access lives in its own bounded context under `internal/domain/billing` (plans, payments, subscriptions, promo codes), with `internal/domain/audit` and `internal/domain/stats` alongside it.
- `internal/application`: use cases such as auth, availability, booking creation, staff lifecycle, subscriptions and payments, the audit trail, dashboards, and admin workflows.
- `internal/infrastructure`: PostgreSQL repositories, JWT and bcrypt, the SMS provider adapters (`internal/infrastructure/sms`), and the payment gateway adapters (`internal/infrastructure/payment`).
- `internal/interfaces/http`: Gin routes, handlers, middleware, validation, and response envelopes.
- `internal/shared`: config, logging, pagination, the injectable clock, and application errors.
- `migrations`: schema and seed data.
- `docs`: OpenAPI documentation.

HTTP handlers only parse requests and call application services. Business rules stay in domain/application code, and PostgreSQL persistence is implemented behind repository interfaces.

Time is injected rather than read from the wall clock. Domain constructors take
an explicit instant and application services hold a `clock.Clock`, so a test can
pin "now" for a whole request path and behaviour never depends on the calendar
date the suite happens to run on. Production leaves the clock unset, which means
`time.Now`.

## Run With Docker

Copy the environment file and start everything:

```bash
cp .env.example .env
docker compose up --build
```

The compose stack starts PostgreSQL, runs migrations including seed data, then starts the API.

API:

- Health: `http://localhost:8080/health`
- Swagger: `http://localhost:8080/swagger/index.html`
- OpenAPI YAML: `http://localhost:8080/docs/openapi.yaml`

Optional pgAdmin:

```bash
docker compose --profile tools up pgadmin
```

## Local Development

Set `DATABASE_URL` to a local PostgreSQL database, then run:

```bash
make migrate-up
make run
```

Useful commands:

```bash
make docker-up
make docker-down
make migrate-up
make migrate-down
make test
make swagger
```

## Environment Variables

- `APP_ENV`: `development` or `production`.
- `HTTP_PORT`: API port, default `8080`.
- `DATABASE_URL`: PostgreSQL connection string.
- `JWT_SECRET`: long random secret used to sign access tokens.
- `JWT_ISSUER`: JWT issuer.
- `ACCESS_TOKEN_TTL`: access token lifetime, for example `24h`.
- `REFRESH_TOKEN_TTL`: refresh session lifetime, default `720h`.
- `CORS_ALLOWED_ORIGINS`: comma-separated allowed origins.
- `CORS_ALLOW_ALL`: defaults to `true` for the frontend integration period; set to `false` to enforce `CORS_ALLOWED_ORIGINS`.
- `PUBLIC_BASE_URL`: public API origin used to build uploaded image URLs.
- `UPLOAD_DIR`: persistent image storage directory.
- `OTP_CODE_LENGTH`, `OTP_TTL`: verification code size and lifetime.
- `OTP_EXPOSE_CODE`: returns the generated code as `data.debug_code` so the flow can be exercised without an SMS provider. Forced off when `APP_ENV=production`.
- `SMS_PROVIDER`: outbound SMS vendor, `kavenegar` or `log`. `log` only records what it would have sent and the process refuses to start with it in production.
- `SMS_KAVENEGAR_API_KEY`: Kavenegar API key. Required when `SMS_PROVIDER=kavenegar`.
- `SMS_KAVENEGAR_SENDER`: originating line. Leave empty to use the account default.
- `SMS_KAVENEGAR_BASE_URL`: override the API host, for a sandbox or an on-premise gateway.
- `SMS_WEBHOOK_SECRET`: authenticates provider delivery callbacks. `/api/v1/sms/webhook` refuses everything until it is set.
- `SMS_MAX_ATTEMPTS`, `SMS_POLL_INTERVAL`: retry budget and how often the outbox is drained.
- `PAYMENT_PROVIDER`: checkout gateway, `zarinpal` or `sandbox`. The sandbox settles nothing and the process refuses to start with it in production.
- `PAYMENT_ZARINPAL_MERCHANT_ID`: Zarinpal merchant id. Required when `PAYMENT_PROVIDER=zarinpal`.
- `PAYMENT_ZARINPAL_BASE_URL`: override the API host, for the Zarinpal sandbox.
- `PAYMENT_CALLBACK_URL`: where the gateway returns the customer. Defaults to `PUBLIC_BASE_URL` + `/api/v1/payments/webhook`. It is server owned, so a client can never redirect a payment elsewhere.
- `PAYMENT_WEBHOOK_SECRET`: authenticates gateway notifications. `/api/v1/payments/webhook` refuses everything until it is set.

## Seed Users

All seed users use password `password`.

- `admin` / `ADMIN`
- `owner` / `BUSINESS_OWNER`
- `customer` / `CUSTOMER`
- `staff` / `STAFF`

## First User

Create a customer or business owner with:

```bash
curl -X POST http://localhost:8080/api/v1/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"username":"newowner","password":"Password123!","full_name":"New Owner","role":"BUSINESS_OWNER"}'
```

Admins are intentionally not self-registerable. Use the seeded `admin` user or create admins through an internal operational process.

The primary business-owner flow uses a mobile OTP. The code is random,
short-lived, single-use, and bound to the phone and purpose it was issued for;
only its hash is stored. In development `OTP_EXPOSE_CODE=true` returns the code
as `data.debug_code` so the flow can be exercised without an SMS provider. That
never happens when `APP_ENV=production`.

```bash
curl -X POST http://localhost:8080/api/v1/auth/otp/request \
  -H 'Content-Type: application/json' \
  -d '{"phone":"09121234567","purpose":"REGISTER"}'

curl -X POST http://localhost:8080/api/v1/auth/otp/verify \
  -H 'Content-Type: application/json' \
  -d '{"phone":"09121234567","code":"418302","purpose":"REGISTER","full_name":"Hora Owner","role":"BUSINESS_OWNER"}'
```

The response carries an `access_token` and a `refresh_token`. Sessions rotate:

```bash
curl -X POST http://localhost:8080/api/v1/auth/refresh \
  -H 'Content-Type: application/json' \
  -d '{"refresh_token":"<refresh_token>"}'

curl -X POST http://localhost:8080/api/v1/auth/logout \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"all_sessions":true}'
```

## Availability

A business has one source of truth for when it can be booked: a repeating
`weekly_hours` schedule, per-date exceptions, temporary blocks, and a booking
policy.

```bash
curl -X PUT http://localhost:8080/api/v1/businesses/$BUSINESS_ID/availability \
  -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "timezone": "Asia/Tehran",
    "weekly_hours": [
      {"weekday": 6, "closed": false,
       "periods": [{"open":"09:00","close":"13:00"}, {"open":"15:00","close":"20:00"}]}
    ],
    "date_overrides": [
      {"date":"2026-08-09","mode":"EXPLICIT_SLOTS",
       "explicit_slots":[{"start":"09:00"},{"start":"10:00"},{"start":"14:00"}]},
      {"date":"2026-08-10","closed": true}
    ],
    "booking_settings": {
      "min_notice_minutes": 60, "booking_horizon_days": 60,
      "appointment_gap_minutes": 30,
      "online_booking_hours": {"enabled": true, "open": "07:00", "close": "23:00"}
    }
  }'
```

Key behaviour:

- A `date_override` takes complete precedence over `weekly_hours` for its date,
  and `closed: true` produces no slot at all.
- `PERIODS` mode generates slots from the working intervals and the service
  duration. `EXPLICIT_SLOTS` mode offers exactly the listed times, so removing
  an hour leaves that time free. The two never both feed one date.
- `appointment_gap_minutes` is the minimum distance between the end of one
  appointment and the start of the next, enforced identically for generated and
  explicit slots. A slot is only offered when the service duration and that gap
  both fit inside the working period.
- `PUT /availability` is atomic. An invalid part leaves the stored schedule
  untouched, and the error names the exact field, for example
  `date_overrides[2].periods[0].close`.
- `PUT /availability/dates/{date}` replaces one date and its entire slot list;
  `DELETE` on the same path returns the date to `weekly_hours`.
- `online_booking_hours` limits when a request may be submitted, not when the
  appointment may take place. `open == close` and `enabled: false` both mean
  around the clock, and `open > close` crosses midnight. The owner's manual
  bookings are exempt.

## Publishing

Owner publishing and admin approval are tracked separately, and the public page
needs both:

```bash
curl "http://localhost:8080/api/v1/businesses/slug-availability?slug=hora-beauty" \
  -H "Authorization: Bearer $OWNER_TOKEN"

curl -X POST http://localhost:8080/api/v1/businesses/$BUSINESS_ID/publish \
  -H "Authorization: Bearer $OWNER_TOKEN"
```

The slug check is advisory for the wizard; the unique index decides, and create
and update can still return `SLUG_TAKEN`. Publishing also needs an active
subscription — see [Subscriptions and Payments](#subscriptions-and-payments) —
and returns `403 SUBSCRIPTION_REQUIRED` without one.

## Logo and Theme Colours

Upload the image first, then reference the returned `file_id`:

```bash
FILE_ID=$(curl -s -X POST http://localhost:8080/api/v1/uploads/images \
  -H "Authorization: Bearer $OWNER_TOKEN" -F image=@logo.png | jq -r '.data.file_id')

curl -X POST http://localhost:8080/api/v1/businesses \
  -H "Authorization: Bearer $OWNER_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"slug\":\"hora-beauty\",\"name\":\"سالن زیبایی هورا\",\"category\":\"beauty\",
       \"latitude\":35.7,\"longitude\":51.4,\"logo_file_id\":\"$FILE_ID\",
       \"theme_colors\":{\"primary\":\"#2563EB\",\"secondary\":\"#0F172A\",\"accent\":\"#F59E0B\"}}"
```

`theme_colors` is required for a new business and must contain all three
`#RRGGBB` values; a partial object is rejected with 422. Every endpoint that
returns a full business returns the same `logo` object (null when unset) and the
same `theme_colors`. Sending `"logo_file_id": null` in a PATCH clears the logo;
omitting the field leaves it alone, and the previous file is not deleted
immediately.

## Manual Bookings

```bash
curl -X POST http://localhost:8080/api/v1/businesses/$BUSINESS_ID/bookings/manual \
  -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Idempotency-Key: unique-key-1' \
  -H 'Content-Type: application/json' \
  -d '{"service_id":"'$SERVICE_ID'","start_time":"2026-08-08T12:00:00+03:30",
       "customer_name":"علی رضایی","customer_phone":"09121234567","notes":"رزرو تلفنی"}'
```

Repeating the request with the same `Idempotency-Key` returns the booking that
already exists instead of creating a second one.

## Test Booking Creation

Login as the seeded customer:

```bash
TOKEN=$(curl -s -X POST http://localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"customer","password":"password"}' | jq -r '.data.access_token')
```

Create a booking against the seeded business:

```bash
curl -X POST http://localhost:8080/api/v1/bookings \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "business_id":"10000000-0000-0000-0000-000000000001",
    "service_id":"20000000-0000-0000-0000-000000000001",
    "staff_id":"30000000-0000-0000-0000-000000000001",
    "start_time":"2026-07-01T10:00:00Z",
    "notes":"Please keep it short."
  }'
```

Submitting another booking that overlaps an existing one returns `409` with the
stable code `SLOT_UNAVAILABLE`.

Customers can also book without an account through `POST /api/v1/public/bookings`.
That booking is **confirmed immediately**: it is never `PENDING`, the owner has
nothing to approve, and the slot becomes unavailable to everyone else as soon as
it is stored. The response carries a tracking token used by the public view and
cancel endpoints. Service prices are integer Iranian rials in `price_rials`.

Double booking is prevented by the schema, not only by a check before the
insert. Three things stack up:

- Every booking write takes a transaction advisory lock on its business, so two
  requests for the same business queue behind each other and the in-transaction
  conflict check is decisive.
- A `BEFORE INSERT` trigger reads the business's own `appointment_gap_minutes`
  and rejects any active booking that stands in the way. It treats a booking
  with no staff member as occupying the business as a whole, which the exclusion
  constraints cannot express on their own: one of them only compares
  staff-assigned rows and the other only unassigned ones.
- The GiST exclusion constraints on the staff member and on the business remain
  as the backstop, and inserts run under serializable isolation.

Two concurrent requests for the same slot therefore cannot both succeed, the
appointment gap holds under concurrency as well as in a quiet pre-check, and the
loser always gets `409 SLOT_UNAVAILABLE`.

## Outbound SMS

Messages are written to the `sms_messages` outbox inside the request and
delivered by a background worker, so a slow or failing provider never delays or
rolls back a booking. The outbox records status, attempt count, the provider
error, and the provider message id, so delivery can be monitored:

```sql
SELECT template, status, attempts, last_error, provider_message_id
FROM sms_messages ORDER BY created_at DESC LIMIT 50;
```

Queued messages cover a new booking for the owner, an immediate confirmation for
the customer, a cancellation notice, and an optional reminder controlled by
`booking_settings.reminder_minutes_before`. Cancelling an appointment cancels its
pending reminder.

### Configuring Kavenegar

Kavenegar is a domestic Iranian gateway, so it reaches MCI, Irancell, and
Rightel numbers without an international route.

```bash
SMS_PROVIDER=kavenegar
SMS_KAVENEGAR_API_KEY=your-api-key
SMS_KAVENEGAR_SENDER=10004346         # optional; empty uses the account default
SMS_WEBHOOK_SECRET=a-long-random-secret
```

The stored `+98…` number is converted to the domestic `09…` form before it is
sent, and the message body travels as form data rather than in a query string,
so a verification code never lands in an access log. Nothing logs a message
body; only its length and a masked recipient are recorded.

Point the Kavenegar delivery callback at:

```
https://your-host/api/v1/sms/webhook?token=<SMS_WEBHOOK_SECRET>
```

The endpoint authenticates the request itself: an HMAC-SHA256 of the raw body in
`X-Signature` is preferred, and the shared secret in `token` is accepted because
Kavenegar does not sign its callbacks. It stays closed until `SMS_WEBHOOK_SECRET`
is set. Applying a report is idempotent — it matches on the provider's own
message id and re-states a terminal status — so a retried callback is harmless
and a report naming a message this system never sent changes nothing.

Admins can inspect the outbox over the API instead of over SQL:

```bash
curl "http://localhost:8080/api/v1/admin/sms-messages?status=FAILED" \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

Adding another vendor means implementing `sms.Provider` (`Name` and `Send`) in
`internal/infrastructure/sms` and wiring it into `selectSMSProvider` in
[cmd/api/main.go](cmd/api/main.go); no caller changes. Implementing
`sms.ReceiptDecoder` as well gives that vendor delivery callbacks too. In
development `SMS_PROVIDER=log` records what would have been sent; production
refuses to start with it, so a live deployment can never silently "send" through
a mock.


## Subscriptions and Payments

Publishing a page and taking public bookings are paid features. Both check for
an active subscription and refuse with the stable code `SUBSCRIPTION_REQUIRED`
when there is none. Unpublishing never checks, so a business whose term lapsed
can still take its page down.

Plans are server owned. The price list is public:

```bash
curl http://localhost:8080/api/v1/plans
```

```json
{
  "success": true,
  "message": "plans",
  "data": [
    { "code": "MONTHLY",   "price_rials": 4900000,  "currency": "IRR", "duration_days": 30 },
    { "code": "QUARTERLY", "price_rials": 13500000, "currency": "IRR", "duration_days": 90 },
    { "code": "YEARLY",    "price_rials": 49000000, "currency": "IRR", "duration_days": 365 }
  ]
}
```

A checkout names a plan and nothing else. The amount, currency, and term are
copied from the plan record, so a client cannot buy a year for the price of a
month:

```bash
curl -X POST http://localhost:8080/api/v1/payments/checkout \
  -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Idempotency-Key: checkout-1' \
  -H 'Content-Type: application/json' \
  -d '{"business_id":"'$BUSINESS_ID'","plan_code":"QUARTERLY"}'
```

The reply carries a `redirect_url`. Repeating the request with the same
`Idempotency-Key` returns the checkout that was already started rather than
charging twice.

### Configuring Zarinpal

```bash
PAYMENT_PROVIDER=zarinpal
PAYMENT_ZARINPAL_MERCHANT_ID=your-merchant-id
PUBLIC_BASE_URL=https://your-host
PAYMENT_WEBHOOK_SECRET=a-long-random-secret
```

Register this callback with the gateway:

```
https://your-host/api/v1/payments/webhook?token=<PAYMENT_WEBHOOK_SECRET>
```

The notification only says which authority to look at; it never decides the
outcome. The adapter verifies the request, then asks Zarinpal itself what
happened, and that verification is what settles the payment and reports the
amount. A notification whose amount disagrees with what was charged is refused
with `PAYMENT_AMOUNT_MISMATCH`.

Settling is idempotent twice over: the payment leaves `PENDING` only once,
because the update is conditional on it still being pending, and `subscriptions`
carries a unique index on `payment_id`, so even a lost race cannot grant a
second term. A replayed success reports the subscription the first delivery
granted and returns `applied: false`.

In development `PAYMENT_PROVIDER=sandbox` settles nothing and points its
`redirect_url` straight back at the callback, so a whole checkout can be
completed by following one link. Production refuses to start with it.

### Promo codes and admin grants

A promo code grants a term without a payment. Expiry, overall usage cap,
per-user cap, and per-business cap are all checked and claimed inside one
transaction, so two concurrent redemptions of the last remaining use cannot both
succeed:

```bash
curl -X POST http://localhost:8080/api/v1/promo-codes/redeem \
  -H "Authorization: Bearer $OWNER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"business_id":"'$BUSINESS_ID'","code":"WELCOME90"}'
```

An admin can hand out a fixed term directly, which is how a 90 day trial is
issued:

```bash
curl -X POST http://localhost:8080/api/v1/admin/businesses/$BUSINESS_ID/subscriptions/grant \
  -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"duration_days":90,"reason":"دوره آزمایشی سه‌ماهه"}'
```

Every grant, payment, and redemption extends whatever term the business already
holds rather than replacing it, so paid-for days are never thrown away. The
owner reads the current state at
`GET /api/v1/businesses/{business_id}/subscription`.

Promo codes are seeded operationally rather than through the API. Insert one
directly:

```sql
INSERT INTO promo_codes (code, duration_days, max_redemptions, max_per_user, max_per_business, expires_at)
VALUES ('WELCOME90', 90, 500, 1, 1, now() + interval '90 days');
```

## Staff Management

```bash
curl -X PATCH http://localhost:8080/api/v1/businesses/$BUSINESS_ID/staff/$STAFF_ID \
  -H "Authorization: Bearer $OWNER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"سارا محمدی","assigned_service_ids":["'$SERVICE_ID'"],
       "weekly_hours":[{"weekday":6,"periods":[{"open":"10:00","close":"14:00"}]}]}'

curl -X DELETE http://localhost:8080/api/v1/businesses/$BUSINESS_ID/staff/$STAFF_ID \
  -H "Authorization: Bearer $OWNER_TOKEN"
```

`DELETE` archives rather than deletes. The member's record and every booking
that names them survive untouched; they simply stop appearing on the public page
and in newly generated slots. The reply reports how many future appointments
they still hold — those are deliberately left alone, because rehoming or
cancelling somebody else's booking is the owner's decision, not a side effect of
tidying the roster. `PATCH` with `"active": true` puts them back.

`weekly_hours` on a member is their own schedule and is applied when their slots
are generated. A partial unique index refuses a second *active* member with the
same name in one business, which is what an accidentally repeated "default
staff" looks like; the code is `STAFF_NAME_TAKEN`.

## Dashboards and the Audit Trail

```bash
curl "http://localhost:8080/api/v1/businesses/$BUSINESS_ID/stats?from=2026-07-01&to=2026-08-01" \
  -H "Authorization: Bearer $OWNER_TOKEN"

curl http://localhost:8080/api/v1/admin/stats -H "Authorization: Bearer $ADMIN_TOKEN"
```

Both aggregate in SQL rather than by paging rows into memory. Without a range
they report the last 30 days; a range longer than a year is refused.
`revenue_rials` is the list price of the completed appointments in the range and
is an indication rather than an accounting figure.

The audit trail is append-only and records availability edits, booking status
changes, the publish lifecycle, staff changes, admin actions, and every
financial and entitlement action:

```bash
curl "http://localhost:8080/api/v1/admin/audit-events?action=SUBSCRIPTION_GRANTED" \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

Every admin listing takes the same shape — `q` for free text, typed filters,
`sort` as `column:direction`, and `page`/`per_page` — so one frontend table
component can drive all of them. Only the columns a listing declares are
sortable; an unknown value falls back to the default rather than failing the
request.

## Branding, Ordering, and Previews

`branding` carries the public page's copy and its social links as one structured
document. Links must be absolute `http` or `https` addresses, and platform keys
are normalized to lowercase and must be unique:

```json
{
  "branding": {
    "tagline": "زیبایی در آرامش",
    "about": "سالن تخصصی رنگ و مراقبت مو",
    "social_links": [
      { "platform": "instagram", "url": "https://instagram.com/hora" },
      { "platform": "telegram",  "url": "https://t.me/hora" }
    ]
  }
}
```

Services carry a `sort_order` that decides the order the public page lists them
in, with the name breaking ties.

An owner can look at an unpublished page exactly as a customer would:

```bash
TOKEN=$(curl -s -X POST http://localhost:8080/api/v1/businesses/$BUSINESS_ID/preview-token \
  -H "Authorization: Bearer $OWNER_TOKEN" | jq -r '.data.token')

curl "http://localhost:8080/api/v1/public/businesses/hora-beauty?preview_token=$TOKEN"
```

The token is signed rather than stored, is bound to one business, and expires in
30 minutes. Preview is read-only: the response carries `preview: true` and
reports booking as closed, and public booking itself ignores the token entirely.

## Customer Cancellation

`booking_settings.cancellation_deadline_hours` is enforced on the server, not
only by hiding a button. Once the window has closed the public cancel endpoint
returns `403` with `CANCELLATION_DEADLINE_PASSED` and reports the deadline it
applied. Zero means the customer may cancel right up to the appointment, and the
owner can cancel at any time.

## Tests

```bash
make test
```

Repository tests that need a real schema are skipped unless `TEST_DATABASE_URL`
points at a migrated database:

```bash
TEST_DATABASE_URL='postgres://booking:booking@localhost:5432/booking?sslmode=disable' go test ./...
```

## Remaining Gaps

- Images are stored on local disk under `UPLOAD_DIR` (the `uploads_data` Docker
  volume). Replace this with object storage before scaling horizontally. Files
  replaced as a logo are left in place; unused-file cleanup is not implemented.
- Promo codes are created operationally with SQL. There is no admin API for
  minting them, because the shape of that console is a product decision rather
  than something to guess at; the schema, the limits, and the redemption path
  are all in place for one to sit on top of.
- Subscriptions never renew themselves. A lapsed term simply stops satisfying
  the entitlement gate, and the owner buys another. Recurring billing needs a
  gateway that supports it and a product decision about dunning.
- `revenue_rials` on the owner dashboard is the list price of completed
  appointments. It knows nothing about discounts, tips, or money settled outside
  the system, and is not an accounting figure.
