-- Separate optional training defaults from authentication and AI consent.
CREATE TABLE training_preferences (
    owner_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    goal text CHECK (goal IN ('strength','muscle','endurance','fitness')),
    experience text CHECK (experience IN ('beginner','intermediate','advanced')),
    days_per_week smallint CHECK (days_per_week BETWEEN 1 AND 7),
    minutes smallint CHECK (minutes BETWEEN 5 AND 180),
    location text CHECK (location IN ('home','gym','both')),
    equipment text[] NOT NULL DEFAULT '{}' CHECK (
        cardinality(equipment) <= 100 AND coalesce(array_ndims(equipment), 1) = 1
        AND array_position(equipment, NULL) IS NULL
    ),
    dumbbell_increment_lb double precision CHECK (dumbbell_increment_lb BETWEEN 0.01 AND 100),
    progression text CHECK (progression IN ('standard','conservative'))
);
ALTER TABLE training_preferences ENABLE ROW LEVEL SECURITY;
ALTER TABLE training_preferences FORCE ROW LEVEL SECURITY;
CREATE POLICY training_owner ON training_preferences FOR ALL
    USING (owner_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid)
    WITH CHECK (owner_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid);

-- One row per exercise keeps preferences and exclusions mutually exclusive.
CREATE TABLE training_exercise_choices (
    owner_id uuid NOT NULL REFERENCES training_preferences(owner_id) ON DELETE CASCADE,
    exercise_slug text NOT NULL REFERENCES exercise_catalog(slug) ON DELETE CASCADE,
    avoid boolean NOT NULL,
    PRIMARY KEY (owner_id, exercise_slug)
);
CREATE TRIGGER training_exercise_owner BEFORE INSERT OR UPDATE OF owner_id, exercise_slug ON training_exercise_choices
    FOR EACH ROW EXECUTE FUNCTION guard_exercise_owner();
ALTER TABLE training_exercise_choices ENABLE ROW LEVEL SECURITY;
ALTER TABLE training_exercise_choices FORCE ROW LEVEL SECURITY;
CREATE POLICY training_choice_owner ON training_exercise_choices FOR ALL
    USING (owner_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid)
    WITH CHECK (owner_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid);
