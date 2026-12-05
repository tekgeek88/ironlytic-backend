#!/bin/sh
set -eu

: "${DATABASE_URL:?Migration database URL is required}"
: "${DB_RUNTIME_ROLE:?Application database role is required}"

case "${IRONLYTIC_MIGRATION_TARGET:-}" in
  staging-pilot)
    if [ "${IRONLYTIC_PILOT_GATE:-}" != private-access-verified-v1 ] ||
       [ "$DB_RUNTIME_ROLE" != ironlytic_staging_pilot_app ]; then
      echo "Staging migration requires the verified private-access gate and the dedicated runtime role." >&2
      exit 1
    fi
    # Verify the connected database itself before migrate can create its bookkeeping table.
    # The pilot provisioner sets this comment when it creates the dedicated database.
    verified=$(psql -X --no-password --quiet --no-align --tuples-only --dbname="$DATABASE_URL" \
      --set=ON_ERROR_STOP=1 --file=- <<'SQL'
BEGIN READ ONLY;
SELECT current_database() = 'ironlytic_staging_pilot'
   AND current_user = 'ironlytic_staging_pilot_owner'
   AND session_user = current_user
   AND current_schema() = 'public'
   AND db.datdba = owner_role.oid
   AND pg_catalog.shobj_description(db.oid, 'pg_database') = 'ironlytic/staging-pilot/v1'
   AND owner_role.rolcanlogin AND NOT (owner_role.rolsuper OR owner_role.rolbypassrls)
   AND runtime_role.rolcanlogin
   AND NOT (runtime_role.rolsuper OR runtime_role.rolbypassrls OR runtime_role.rolcreaterole
            OR runtime_role.rolcreatedb OR runtime_role.rolreplication OR runtime_role.rolinherit)
   AND NOT EXISTS (SELECT FROM pg_catalog.pg_auth_members WHERE member = runtime_role.oid)
FROM pg_catalog.pg_database db
JOIN pg_catalog.pg_roles owner_role ON owner_role.rolname = current_user
JOIN pg_catalog.pg_roles runtime_role ON runtime_role.rolname = 'ironlytic_staging_pilot_app'
WHERE db.datname = current_database();
COMMIT;
SQL
    )
    if [ "$verified" != t ]; then
      echo "Staging migration refused: database, marker, schema or login privileges differ from the pilot configuration." >&2
      exit 1
    fi
    ;;
  '')
    if [ "$DB_RUNTIME_ROLE" = ironlytic_staging_pilot_app ] || [ -n "${IRONLYTIC_PILOT_GATE:-}" ]; then
      echo "The staging pilot requires an explicit staging-pilot migration target." >&2
      exit 1
    fi
    ;;
  *)
    echo "Unknown Ironlytic migration target." >&2
    exit 1
    ;;
esac

migrate -path /migrations -database "$DATABASE_URL" up
exec psql -X --no-password --dbname="$DATABASE_URL" --set=ON_ERROR_STOP=1 \
  --set=schema=public --set=runtime="$DB_RUNTIME_ROLE" \
  --file=/opt/ironlytic/runtime-grants.sql
