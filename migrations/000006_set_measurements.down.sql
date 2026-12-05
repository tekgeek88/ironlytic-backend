-- A rollback to the strength-only schema cannot represent a timed or sided set.
-- Validating this constraint protects the recorded measurements during rollback.
ALTER TABLE workout_sets ADD CONSTRAINT rollback_strength_only CHECK (
    weight_lb IS NOT NULL AND reps IS NOT NULL AND duration_sec IS NULL AND distance_m IS NULL AND side IS NULL
);
ALTER TABLE workout_sets
    ALTER COLUMN weight_lb SET NOT NULL,
    ALTER COLUMN reps SET NOT NULL,
    DROP CONSTRAINT rollback_strength_only,
    DROP CONSTRAINT workout_set_definition_fk,
    DROP CONSTRAINT workout_set_measurements,
    DROP COLUMN tracking_type,
    DROP COLUMN duration_sec,
    DROP COLUMN distance_m,
    DROP COLUMN side;
ALTER TABLE exercise_catalog DROP CONSTRAINT exercise_catalog_slug_tracking_key;
