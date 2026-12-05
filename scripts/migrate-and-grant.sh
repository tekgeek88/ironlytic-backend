#!/bin/sh
set -eu

: "${DATABASE_URL:?Migration database URL is required}"
: "${DB_RUNTIME_ROLE:?Application database role is required}"

migrate -path /migrations -database "$DATABASE_URL" up
exec psql -X --no-password --dbname="$DATABASE_URL" --set=ON_ERROR_STOP=1 \
  --set=schema=public --set=runtime="$DB_RUNTIME_ROLE" \
  --file=/opt/ironlytic/runtime-grants.sql
