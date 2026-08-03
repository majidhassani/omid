# Omid Booking Backend

Production-minded Go backend for a smart local service booking marketplace. It connects customers with appointment-based local businesses such as barbers, salons, clinics, consultants, and trainers.

## Architecture

The project follows a clean DDD-style layout:

- `cmd/api`: service entrypoint and dependency wiring.
- `internal/domain`: framework-free entities, repository contracts, and domain policies.
- `internal/application`: use cases such as auth, booking creation, review eligibility, favorites, referrals, and admin workflows.
- `internal/infrastructure`: PostgreSQL repositories, JWT, and bcrypt implementations.
- `internal/interfaces/http`: Gin routes, handlers, middleware, validation, and response envelopes.
- `internal/shared`: config, logging, pagination, and application errors.
- `migrations`: schema and seed data.
- `docs`: OpenAPI documentation.

HTTP handlers only parse requests and call application services. Business rules stay in domain/application code, and PostgreSQL persistence is implemented behind repository interfaces.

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
- `SMS_PROVIDER`: outbound SMS vendor. `log` only records what it would have sent and is refused in production.
- `SMS_MAX_ATTEMPTS`, `SMS_POLL_INTERVAL`: retry budget and how often the outbox is drained.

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
and update can still return `SLUG_TAKEN`.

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
insert. `bookings` carries GiST exclusion constraints on the staff member and,
for businesses without staff, on the business itself, and inserts run in a
serializable transaction. Two concurrent requests for the same slot therefore
cannot both succeed; the loser gets `SLOT_UNAVAILABLE`.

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

Adding a vendor means implementing `sms.Provider` (`Name` and `Send`) in
`internal/infrastructure/sms` and wiring it into `selectSMSProvider` in
[cmd/api/main.go](cmd/api/main.go); no caller changes. Until one is configured,
`SMS_PROVIDER=log` records what would have been sent, and production refuses it
so messages fail visibly in the outbox rather than disappearing.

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
- Subscriptions, payments, and promo codes are not implemented, so
  `SUBSCRIPTION_REQUIRED` is never returned and publishing is gated only on
  owner publish plus admin approval.
- Staff update and delete endpoints, and the P2 items (aggregate statistics,
  audit log, cancellation deadlines, service ordering), are not implemented.
