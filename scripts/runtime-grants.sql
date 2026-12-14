-- Run as migration owner. psql variables "schema" and "runtime" identify a dedicated
-- application schema and non-owner login. Grants use an allowlist so a migration
-- adding sensitive bookkeeping or other tables does not implicitly expose them.
BEGIN;
GRANT USAGE ON SCHEMA :"schema" TO :"runtime";
REVOKE DELETE ON :"schema".users FROM :"runtime";
GRANT SELECT, INSERT ON :"schema".users TO :"runtime";
GRANT UPDATE (password_hash, last_login_at, weight_unit, distance_unit, planner_use_history, deleted_at, updated_at) ON :"schema".users TO :"runtime";
GRANT SELECT, INSERT ON :"schema".password_resets TO :"runtime";
GRANT UPDATE (token_hash, issued_at, expires_at, consumed_at, window_started_at, request_count)
    ON :"schema".password_resets TO :"runtime";
GRANT SELECT, INSERT ON :"schema".sessions TO :"runtime";
GRANT UPDATE (last_seen_at, revoked_at, updated_at) ON :"schema".sessions TO :"runtime";
GRANT SELECT, INSERT, UPDATE, DELETE ON
    :"schema".workouts, :"schema".workout_exercises, :"schema".workout_sets,
    :"schema".deleted_workout_sets, :"schema".exercise_categories, :"schema".exercise_catalog, :"schema".exercise_preferences,
    :"schema".training_preferences, :"schema".training_exercise_choices,
    :"schema".routines, :"schema".routine_exercises, :"schema".workout_targets,
    :"schema".workout_target_completions, :"schema".workout_set_timers TO :"runtime";
GRANT USAGE ON SEQUENCE :"schema".workout_exercises_position_seq,
    :"schema".workout_sets_position_seq, :"schema".routines_position_seq TO :"runtime";
COMMIT;
