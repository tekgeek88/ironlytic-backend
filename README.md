# Ironlytic API

Go/Gin API with PostgreSQL persistence. The workout routes use the existing session cookie. Each account has its own workout log and exercise history.

## Run the workout pilot locally

Use Go 1.25 or newer, Docker Compose and the golang-migrate CLI. From this repository:

```sh
cp -n .env.development.example .env.development
docker compose --env-file .env.development up -d --wait postgres
make migrate-up
make run
```

The API runs on port 8080. PostgreSQL is available to the Mac on `127.0.0.1:5433` and listens on port 5432 inside its container. For an existing local configuration, set `DB_PORT` in `.env.development` to a free host port. The Compose command above, the API and migrations all read that setting. For plain HTTP use `SESSION_COOKIE_NAME=ironlytic_session` and `COOKIE_SECURE=false`. The sibling web project's Vite dev server proxies API requests to port 8080.

## Verify with PostgreSQL

Point `IRONLYTIC_TEST_DATABASE_URL` at a disposable PostgreSQL 16 database that can create schemas and the pgcrypto extension. Then run `go test ./... -count=1`. The workout integration test creates an isolated schema and two test accounts, applies the versioned migrations, and exercises registration, ownership checks, recording sets, retries, corrections, finished-session progress and repetition. The existing CI test job supplies a PostgreSQL service automatically.
