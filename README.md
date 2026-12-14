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

## Workout review and exercise library

Apply migration `000017_workout_review_and_exercise_preferences` and reapply `scripts/runtime-grants.sql` before starting this API. The runtime check now includes the owner-scoped preferences table. Migration 17 is additive. Rolling it down drops feedback, preferences and merge markers and does not undo confirmed history moves.

- `PUT /workouts/:workoutId/finish` accepts optional `effort` (same values as set ratings) and a workout `note` of up to 1,000 characters. Only the first successful finish sets them. Workout details include both.
- `PUT /workouts/:workoutId/discard` requires an explicit `expectedSetCount`. It removes an active workout and its sets under the workout lock. A changed count or finished workout returns a conflict. The original routine stays intact. The original DELETE endpoint remains limited to empty active workouts.
- `PUT /workouts/:workoutId/exercises/:slug/sets/:setId` accepts `addToFinished: true` to append a missed set to an existing exercise in a finished session. Use a new set ID, zero revision and no target ID. Retry with the same ID and payload. Start and finish times remain unchanged.
- Starting a workout with `repeatId` turns the selected finished workout’s recorded sets into unlogged targets. It preserves measurements and sides, excludes archived exercises, and leaves effort and notes blank.
- `GET /workouts/:workoutId/previous-sets` includes exercises added without a routine. It returns the most recent working maximum, two recent working sessions per side and separate ordered warm-up results for each side. Only previous finished visits by the current account are eligible. Logging a warm-up in place of a planned working set leaves the working target open.
- `GET /exercises/:slug/planner-target?useHistory=true` includes ordered comparable working sets under `suggestion.lastSets` when account history is enabled. Older clients can continue using the repeated result and its sources.
- `GET /workouts/:workoutId/summary` returns the completed workout, comparable prior visit and highlights. `GET /statistics?today=YYYY-MM-DD` groups activity by recorded local day. Only working sets count for records and volume. Volume is recorded pounds multiplied by reps, with no extra per-hand multiplier. `GET /exercises/:slug/history` accepts an optional `side=left` or `side=right` before best-set ranking.
- `GET /exercises` includes personal favorites, aliases and prior working performance. `PUT /exercises/:slug/preferences` accepts `favorite` and `aliases` together. An empty list and false clear preferences. Allow up to 12 aliases of 60 characters each.
- `POST /exercises/:slug/merge/preview` takes `destinationSlug`. Review the counts before sending both `destinationSlug` and `previewToken` to `POST /exercises/:slug/merge`. Only a private, active source owned by the caller may be retired. Definitions must match in tracking type, load label and side support. An active session, a workout or routine containing both entries, stale preview or excess aliases blocks the move. Confirmation updates references and combines preferences in one transaction.
- Version 2 backups include workout reviews and an optional `exercisePreferences` section. Old exports without these fields still import. A conflicting preference or reimport of a previously merged source is reported without overwriting the destination.

## Training preferences and workout adjustments

Apply migration `000018_training_preferences` and reapply `scripts/runtime-grants.sql` before starting this API. Deploy the API before the matching web client. The two new tables enforce row-level security. Rolling the migration down removes the saved profile and exercise choices. For application rollback, leave the additive tables in place.

- `GET /training-preferences` returns optional defaults and a revision. Include the revision in `PUT /training-preferences` when replacing the profile. Omit fields to clear them. A stale edit returns 409 unless the requested profile is already saved. Import keeps existing preferences on conflict and maps private exercise references to the receiving account.
- `GET /routines/:routineId/recommendations` reads prior completed working sets by exercise and side. Each result explains a hold, a one-rep change within the planned range or eligibility for a weight increase. Increases require two comparable sessions at the top of the range. Conservative progression requires Easy ratings and halves the allowed percentage step. Avoided exercises, warm-ups and conflicting manual targets are excluded.
- To start with adjustments, send `recommendations` alongside `routineId` in `PUT /workouts/:id`. Use the returned `id` for each selected suggestion and provide `weightLb` only for weight changes. The server checks the current evidence and bounds again. Stale selections return 409. The initial transaction writes workout targets only. Retrying the same workout ID preserves its targets and recorded sets.
- Planner requests can opt into a displayed profile revision via `trainingRevision`. Only applicable preferences and eligible public exercise choices inform generation. Explicit duration and equipment take priority. The profile never enables workout history access. Workout data, notes and private exercise identifiers stay out of the model input.

## Verify with PostgreSQL

Point `IRONLYTIC_TEST_DATABASE_URL` at a disposable PostgreSQL 16 database with an administrator login/password that can create temporary test roles, schemas and the pgcrypto extension. Install Python 3 and psql for the test provisioning helper. Then run `go test ./... -count=1`. Integration tests create isolated schemas, initialize them with the migration login, connect as new restricted API logins, verify database-level ownership boundaries, and exercise registration, ownership checks, recording sets, retries, corrections, finished-session progress and repetition. The existing CI test job supplies a PostgreSQL service automatically.

## Questions, training programs and weekly reviews

These authenticated endpoints use the existing migration 18 schema. Release the API before the web client. No new credentials are needed.

- `POST /planner/ask` takes `question` (up to 300 characters), `today` (local YYYY-MM-DD), `useHistory: true`, and optionally `slug` and `side`. The account must also allow history. Preset questions run locally. The configured model can classify other questions using the question text alone. Ironlytic computes the answer from finished working sets and returns links to the supporting sets. The model cannot issue SQL or see the results. Exercise comparisons use up to 90 days of history. Group coverage compares the most recent seven days with the preceding three weeks.
- `GET /weekly-review?today=YYYY-MM-DD` compares the seven local days ending on the supplied date with the previous seven. The profile goal counts distinct training days. The rotation determines which groups have planned work but no working sets. Personal records use all earlier comparable results. A recap shows up to five recent records and the full count.
- `POST /planner/program` takes a prompt, 2–7 workouts in `days`, and `constraints` with minutes per workout, focus and equipment. Send `trainingRevision` only when the user chooses the displayed preferences. Every exercise and time estimate is validated against the available choices and constraints before returning a draft. Generation does not write routines.
- `POST /routines/program` takes an ordered `routines` array. Each entry has its own client UUID in `id`, a unique name, and exercises with the same targets as a manual routine. The transaction appends all routines to the rotation in order and returns their IDs. Retry the identical payload after a lost response. Conflicts roll back the entire submission. Existing routine edits and account exports continue to work on each routine independently.

### Home gym equipment (migration 19)

- The shared catalog includes eight more cable movements, four Smith machine lifts and bodyweight dips. Existing private exercises, saved equipment, workouts and routines retain their identities.
- `functional trainer` covers the existing cable movements and a dual-stack chest press. A `rope attachment`, `lat pulldown machine`, `cable row machine`, `pull-up bar`, `dip station`, `rack` and `smith machine` are separate capabilities. Smith bench presses need a bench or adjustable bench. A Smith machine does not imply a free barbell.
- The All-in-One Home Gym preset submits ordinary equipment selections. Profile defaults, exercise filters, substitutions, draft choices and complete programs use the same catalog. Deploy migration 19 before the web client. Leave the additive catalog in place during application rollback.
