# Upgrade an existing local workout log

Use this procedure for a Mac already running the version 4 database. The new API needs the exercise-library schema and a restricted database login. Migration 5 removes a column read by the old API. Switch the frontend, API and database together.

## Prepare recovery

From the backend checkout, create private recovery worktrees for the last compatible versions. Keep the recovery directory on your Mac. It holds account data, session records and credentials.

```sh
umask 077
install -d -m 700 "$HOME/Ironlytic-recovery"
recovery_dir=$(mktemp -d "$HOME/Ironlytic-recovery/cutover.XXXXXX")
git worktree add --detach "$recovery_dir/backend-v4" 024608b
git -C ../ironlytic-web worktree add --detach "$recovery_dir/web-v4" e271168
install -m 600 .env.development "$recovery_dir/backend-v4/.env.development"
(cd "$recovery_dir/web-v4" && npm ci)
```

Stop the local API and web development server at the end of a workout. Leave PostgreSQL running. Close any other connections to the source database so PostgreSQL can clone it. Keep writers stopped through the switch.

## Clone and upgrade

Read the source database name and choose a **new** clone name. These commands use the existing local Compose container and its bundled PostgreSQL tools. Verify the version is `4|f` before continuing.

```sh
source_db=$(python3 -B -c 'from scripts.database import API_ENV, read_settings; print(read_settings(API_ENV)["DB_NAME"])')
clone_db="${source_db}_pilot_$(date +%Y%m%d%H%M%S)"
docker exec ironlytic_postgres sh -ec 'psql -wX -U "$POSTGRES_USER" -d "$1" -Atc "SELECT version,dirty FROM schema_migrations"' sh "$source_db"
```

Make a private archive using the container's matching PostgreSQL major version and check the archive catalog. Clone the stopped source database on the same server. If a command fails, leave the API stopped until you resume the old pair or finish the upgrade.

```sh
docker exec ironlytic_postgres sh -ec 'pg_dump -w -U "$POSTGRES_USER" -Fc "$1"' sh "$source_db" > "$recovery_dir/v4.dump" &&
docker exec -i ironlytic_postgres pg_restore --list < "$recovery_dir/v4.dump" > /dev/null &&
docker exec ironlytic_postgres sh -ec 'createdb -w -U "$POSTGRES_USER" --maintenance-db=postgres --template="$1" "$2"' sh "$source_db" "$clone_db"
```

Retaining two databases on one volume provides a quick rollback. If you need to verify the archive independently, create a third empty database and restore the archive there using the container's `pg_restore --single-transaction --exit-on-error --no-owner --no-acl`. Keep a copy on separate private storage for recovery from volume loss.

From the new backend checkout, configure the separate local credentials, then migrate and grant access **to the clone**:

```sh
make db-configure &&
make DB_NAME="$clone_db" migrate-up &&
make DB_NAME="$clone_db" db-provision
```

Set `DB_NAME` in the new backend checkout's `.env.development` to the printed clone name (`echo "$clone_db"`). Leave the recovery checkout's configuration pointing at the source. Start the new API with `make run` and the new web app with `npm run dev` in its checkout. Confirm `/readyz` on the API, then open the app, sign in, and check a known session, its set count and the matching chart. The new exercise picker should include **Abs & Core** and **Cardio**. Resume logging after validation.

## Roll back

Stop the new API and web server. Keep the upgraded clone and archive. From the recovery worktrees run `make run` in `backend-v4` and `npm run dev` in `web-v4`. Both point at the original version 4 data. Before any new workouts are logged this restores the exact cutover point. If someone already recorded activity on the upgraded clone, retain those records and reconcile them before resuming writes on the older branch. Avoid running down migrations on the only copy of new routines or measurements.
