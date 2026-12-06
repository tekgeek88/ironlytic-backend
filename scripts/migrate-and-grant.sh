#!/bin/sh
set -eu

: "${DATABASE_URL:?Migration database URL is required}"
: "${DB_RUNTIME_ROLE:?Application database role is required}"

db_name=
case "${IRONLYTIC_MIGRATION_TARGET:-}" in
  staging-pilot)
    if [ "${IRONLYTIC_PILOT_GATE:-}" != private-access-verified-v1 ] ||
       [ "$DB_RUNTIME_ROLE" != ironlytic_staging_pilot_app ]; then
      echo "Staging migration requires the verified private-access gate and the dedicated runtime role." >&2
      exit 1
    fi
    db_name=ironlytic_staging_pilot
    owner=ironlytic_staging_pilot_owner
    marker=ironlytic/staging-pilot/v1
    ;;
  production)
    if [ "$DB_RUNTIME_ROLE" != ironlytic_production_app ]; then
      echo "Wrong production runtime role." >&2
      exit 1
    fi
    db_name=ironlytic_production
    owner=ironlytic_production_owner
    marker=ironlytic/production/v1
    ;;
  '')
    case "$DB_RUNTIME_ROLE" in
      ironlytic_staging_pilot_app|ironlytic_production_app) echo "Explicit migration target required." >&2; exit 1 ;;
    esac
    if [ -n "${IRONLYTIC_PILOT_GATE:-}" ]; then exit 1; fi
    ;;
  *) echo "Unknown Ironlytic migration target." >&2; exit 1 ;;
esac

if [ -n "${db_name:-}" ]; then
  verified=$(psql -X --no-password --quiet --no-align --tuples-only --dbname="$DATABASE_URL" \
    --set=ON_ERROR_STOP=1 --set=database="$db_name" --set=owner="$owner" \
    --set=marker="$marker" --set=runtime="$DB_RUNTIME_ROLE" --file=- <<'SQL'
BEGIN READ ONLY;
SELECT current_database() = :'database'
   AND current_user = :'owner'
   AND session_user = current_user
   AND current_schema() = 'public'
   AND db.datdba = owner_role.oid
   AND pg_catalog.shobj_description(db.oid, 'pg_database') = :'marker'
   AND owner_role.rolcanlogin AND NOT (owner_role.rolsuper OR owner_role.rolbypassrls)
   AND runtime_role.rolcanlogin
   AND NOT (runtime_role.rolsuper OR runtime_role.rolbypassrls OR runtime_role.rolcreaterole
            OR runtime_role.rolcreatedb OR runtime_role.rolreplication OR runtime_role.rolinherit)
   AND NOT EXISTS (SELECT FROM pg_catalog.pg_auth_members WHERE member = runtime_role.oid)
FROM pg_catalog.pg_database db
JOIN pg_catalog.pg_roles owner_role ON owner_role.rolname = current_user
JOIN pg_catalog.pg_roles runtime_role ON runtime_role.rolname = :'runtime'
WHERE db.datname = current_database();
COMMIT;
SQL
  )
  if [ "$verified" != t ]; then
    echo "Migration refused: database, owner, environment marker or role privileges differ from the target." >&2
    exit 1
  fi
fi

migrate -path /migrations -database "$DATABASE_URL" up
exec psql -X --no-password --dbname="$DATABASE_URL" --set=ON_ERROR_STOP=1 \
  --set=schema=public --set=runtime="$DB_RUNTIME_ROLE" \
  --file=/opt/ironlytic/runtime-grants.sql
