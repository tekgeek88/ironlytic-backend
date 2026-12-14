# Exercise identity and duplicate protection

Exercise slugs remain the identity for routines, workout history, planned targets,
logged sets, and AI-generated routines. A matching name never authorizes merging
exercise histories. The AI planner continues to select from the shared catalog
and returns its canonical slugs.

Creation and rename compare names against the shared catalog and the current
account's private exercises, including archived definitions. Comparison applies
Unicode NFKC normalization, lowercase, final-sigma folding, and removes whitespace
and punctuation. An exact normalized match returns HTTP 409 with error code
`exercise_duplicate` and authorized matching exercise definitions in `matches`.
Names must contain a letter or number. A genuinely different variation can use a
distinct descriptive name. Existing request IDs remain retryable after rename or
archive; the API returns the original identity without overwriting its definition.

`GET /api/v1/exercises?name=...&includeArchived=true` supports normalized name
suggestions. Only shared and the authenticated account's private exercises are
returned. All catalog create/rename operations for an account share an advisory
transaction lock. Import acquires the same lock before opening its serializable
transaction, so waiting on a concurrent creation cannot leave a stale snapshot.

Account export remains schema version 2. Import preserves same-identity retries
and can reuse an unambiguous identical complete private definition; it never
matches by name alone. New private definitions that duplicate a shared name,
conflict with an existing private definition, or duplicate another new definition
inside the backup are reported in preview and rejected atomically on apply.
Legacy backups containing duplicate names may need those variations given
distinct names before importing into a fresh account. Existing legacy identities
are not automatically consolidated, renamed, or deleted.

Run `scripts/staging-exercise-regression.py` after the staging backend deployment
to exercise normalized conflicts, concurrent writes, canonical history, latest
working weights, explicit plans, warmups, active targets, and account round trips.
The script uses isolated synthetic staging accounts and closes them afterward.
