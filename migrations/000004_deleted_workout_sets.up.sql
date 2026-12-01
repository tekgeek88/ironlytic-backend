-- Remember just the identity so retrying a lost Log set response cannot restore it.
CREATE TABLE deleted_workout_sets (
    owner_id uuid NOT NULL,
    workout_id uuid NOT NULL,
    exercise_slug text NOT NULL,
    id uuid NOT NULL,
    PRIMARY KEY (owner_id, workout_id, exercise_slug, id),
    FOREIGN KEY (owner_id, workout_id, exercise_slug) REFERENCES workout_exercises ON DELETE CASCADE
);

ALTER TABLE deleted_workout_sets ENABLE ROW LEVEL SECURITY;
ALTER TABLE deleted_workout_sets FORCE ROW LEVEL SECURITY;
CREATE POLICY workout_owner ON deleted_workout_sets USING (
    owner_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid
);
