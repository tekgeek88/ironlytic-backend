DROP TABLE workout_set_timers;
ALTER TABLE workout_sets DROP COLUMN timed_started_at, DROP COLUMN logged_at, DROP COLUMN rest_before_sec;
ALTER TABLE workouts DROP CONSTRAINT workouts_routine_fk,
    ADD CONSTRAINT workouts_routine_fk FOREIGN KEY (owner_id,routine_id)
    REFERENCES routines DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE routines DROP COLUMN revision, DROP COLUMN last_update_id;
DROP INDEX routines_owner_name;
