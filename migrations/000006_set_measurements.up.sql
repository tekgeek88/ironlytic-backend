ALTER TABLE exercise_catalog
    ADD CONSTRAINT exercise_catalog_slug_tracking_key UNIQUE (slug, tracking_type);

ALTER TABLE workout_sets
    ALTER COLUMN weight_lb DROP NOT NULL,
    ALTER COLUMN reps DROP NOT NULL,
    ADD COLUMN tracking_type text NOT NULL DEFAULT 'weight_reps',
    ADD COLUMN duration_sec integer CHECK (duration_sec > 0),
    ADD COLUMN distance_m numeric(12,2) CHECK (distance_m > 0),
    ADD COLUMN side text CHECK (side IN ('left','right')),
    ADD CONSTRAINT workout_set_definition_fk FOREIGN KEY (exercise_slug, tracking_type)
        REFERENCES exercise_catalog(slug, tracking_type) DEFERRABLE INITIALLY DEFERRED,
    ADD CONSTRAINT workout_set_measurements CHECK (
        CASE tracking_type
          WHEN 'weight_reps' THEN weight_lb IS NOT NULL AND reps IS NOT NULL AND duration_sec IS NULL AND distance_m IS NULL
          WHEN 'reps' THEN reps IS NOT NULL AND weight_lb IS NULL AND duration_sec IS NULL AND distance_m IS NULL
          WHEN 'duration' THEN duration_sec IS NOT NULL AND reps IS NULL AND weight_lb IS NULL AND distance_m IS NULL
          WHEN 'cardio' THEN duration_sec IS NOT NULL AND reps IS NULL AND weight_lb IS NULL
          ELSE false
        END
    );
