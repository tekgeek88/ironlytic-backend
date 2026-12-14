# Ironlytic API

Go/Gin API with PostgreSQL persistence. The workout routes use the existing session cookie. Each account has its own workout log and exercise history.

## Run the workout pilot locally

Use Go 1.25 or newer, Docker Compose, Python 3, psql and the golang-migrate CLI. From this repository:

```sh
make db-configure
docker compose --env-file .env.development up -d --wait postgres
make migrate-up
make db-provision
make run
```

The API runs on port 8080. PostgreSQL is available to the Mac on `127.0.0.1:5433` and listens on port 5432 inside its container. For an existing local configuration, set `DB_PORT` in `.env.development` to a free host port. The Compose command above, the API and migrations all read that setting. For plain HTTP use `SESSION_COOKIE_NAME=ironlytic_session` and `COOKIE_SECURE=false`. The sibling web project's Vite dev server proxies API requests to port 8080.

`make db-configure` prepares two private files. The API reads `.env.development`. Compose and migrations use the schema owner's credentials in `.env.db-admin`. With an existing development volume, run the command against its original `.env.development` first. It preserves the existing owner credential for migrations, generates a separate API credential, and leaves existing data in place. An already-configured setup retains its credentials on a second run. After migrations, `make db-provision` creates the restricted login if needed, applies grants and verifies a connection using its password.

For deployments, supply the API only its restricted `DB_USER` and `DB_PASSWORD`. Use the migration actor's separate secret in the migration job. After applying migrations, run the grants file as that actor for the provisioned runtime login:

```sh
psql -X -v ON_ERROR_STOP=1 -v schema=public -v runtime=ironlytic_app -f scripts/runtime-grants.sql
```

The login must have no elevated flags, role memberships, ownership of application tables, or permission to create objects in the application schema or database. In older databases where PUBLIC can create objects in the application schema, remove that grant as part of provisioning a dedicated schema. The startup check rejects unsafe credentials and schemas missing forced row policies. Account scopes are set by trusted API code per transaction. End users and AI tools should only use authenticated API operations.

## Set feedback

After migration `000016_set_effort`, set writes accept an optional `effort` of `"easy"`, `"just_right"` or `"hard"` alongside `note`. Pass `null` to clear a rating. Omitting the field leaves a new set unrated and preserves an existing rating on a correction.

Workout detail returns the rating or `null`. Previous-set comparisons include the rating when present. Schema version 2 account exports preserve the rating, and older backups without this field still import.

## Verify with PostgreSQL

Point `IRONLYTIC_TEST_DATABASE_URL` at a disposable PostgreSQL 16 database with an administrator login/password that can create temporary test roles, schemas and the pgcrypto extension. Install Python 3 and psql for the test provisioning helper. Then run `go test ./... -count=1`. Integration tests create isolated schemas, initialize them with the migration login, connect as new restricted API logins, verify database-level ownership boundaries, and exercise registration, ownership checks, recording sets, retries, corrections, finished-session progress and repetition. The existing CI test job supplies a PostgreSQL service automatically.
