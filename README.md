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

## Extending Auth

The auth module currently supports username/password plus JWT. To extend it:

- Add login identifiers to the domain, such as `email`, `phone`, and `verified_at` columns.
- Add OTP tables for challenges with hashed codes, expiry, attempts, and delivery channel.
- Keep password, OTP, and OAuth flows as separate application methods that all issue the same JWT claims.
- Add OAuth identities in a separate table keyed by provider and provider subject.
- Preserve `auth.TokenIssuer` and `auth.PasswordHasher` interfaces so handlers and application services remain stable.
