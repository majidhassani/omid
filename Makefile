APP_NAME := omid-booking
DATABASE_URL ?= postgres://booking:booking@localhost:5432/booking?sslmode=disable

.PHONY: run docker-up docker-down migrate-up migrate-down test swagger

run:
	go run ./cmd/api

docker-up:
	docker compose up --build

docker-down:
	docker compose down

migrate-up:
	docker compose run --rm migrate -path /migrations -database postgres://booking:booking@postgres:5432/booking?sslmode=disable up

migrate-down:
	docker compose run --rm migrate -path /migrations -database postgres://booking:booking@postgres:5432/booking?sslmode=disable down 1

test:
	go test ./...

swagger:
	@echo "Swagger/OpenAPI spec is maintained at docs/openapi.yaml and served at /swagger/index.html"
