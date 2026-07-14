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
- `ACCESS_TOKEN_TTL`: token lifetime, for example `24h`.
- `CORS_ALLOWED_ORIGINS`: comma-separated allowed origins.
- `CORS_ALLOW_ALL`: defaults to `true` for the frontend integration period; set to `false` to enforce `CORS_ALLOWED_ORIGINS`.
- `PUBLIC_BASE_URL`: public API origin used to build uploaded image URLs.
- `UPLOAD_DIR`: persistent image storage directory.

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

The primary business-owner flow uses a mocked mobile OTP. No SMS is sent and the code is always `12345`:

```bash
curl -X POST http://localhost:8080/api/v1/auth/otp/request \
  -H 'Content-Type: application/json' \
  -d '{"phone":"09121234567","purpose":"REGISTER"}'

curl -X POST http://localhost:8080/api/v1/auth/otp/verify \
  -H 'Content-Type: application/json' \
  -d '{"phone":"09121234567","code":"12345","full_name":"Hora Owner","role":"BUSINESS_OWNER"}'
```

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

Submitting another booking for the same staff member with an overlapping time range returns `409 CONFLICT`.

Customers can also book without an account through `POST /api/v1/public/bookings`. The response contains a tracking token used by the public view and cancel endpoints. Service prices are integer Iranian rials in the `price_rials` field.

## Mock Integrations

- OTP challenges are persisted with expiry and attempt/request limits, but verification uses the fixed code `12345`.
- SMS booking notifications use a no-op sender. Internal booking notifications are still persisted and available through `/api/v1/notifications`.
- Images are stored in the persistent `uploads_data` Docker volume. Replace local storage with object storage before horizontal scaling.
