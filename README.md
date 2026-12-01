# Ironlytic API

Go/Gin API with PostgreSQL persistence. The workout routes use the existing session cookie. Each account has its own workout log and exercise history.

## Run the workout pilot locally

Use Go 1.25 or newer, Docker Compose and the golang-migrate CLI. From this repository:

```sh
cp -n .env.development.example .env.development
docker compose up -d postgres
make migrate-up
make run
```

The development example configures port 8080 and a local HTTP session cookie. If you already have a local configuration, check its database target before applying migrations; for plain HTTP use `SESSION_COOKIE_NAME=ironlytic_session` and `COOKIE_SECURE=false`. The sibling web project's Vite dev server proxies API requests to port 8080.

## Verify with PostgreSQL

Point `IRONLYTIC_TEST_DATABASE_URL` at a disposable PostgreSQL 16 database that can create schemas and the pgcrypto extension. Then run `go test ./... -count=1`. The workout integration test creates an isolated schema and two test accounts, applies the versioned migrations, and exercises registration, ownership checks, recording sets, retries, corrections, finished-session progress and repetition. The existing CI test job supplies a PostgreSQL service automatically.
