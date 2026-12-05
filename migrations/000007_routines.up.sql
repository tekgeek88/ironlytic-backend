CREATE TABLE routines (
    owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id uuid NOT NULL,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    position bigint GENERATED ALWAYS AS IDENTITY,
    create_fingerprint bytea NOT NULL,
    PRIMARY KEY (owner_id, id)
);

CREATE TABLE routine_exercises (
    owner_id uuid NOT NULL,
    routine_id uuid NOT NULL,
    exercise_slug text NOT NULL REFERENCES exercise_catalog(slug) DEFERRABLE INITIALLY DEFERRED,
    position integer NOT NULL CHECK (position > 0),
    targets jsonb NOT NULL CHECK (jsonb_typeof(targets) = 'array'),
    PRIMARY KEY (owner_id, routine_id, exercise_slug),
    UNIQUE (owner_id, routine_id, position),
    FOREIGN KEY (owner_id, routine_id) REFERENCES routines ON DELETE CASCADE
);
CREATE TRIGGER routine_exercise_owner BEFORE INSERT OR UPDATE OF owner_id, exercise_slug ON routine_exercises
    FOR EACH ROW EXECUTE FUNCTION guard_exercise_owner();

ALTER TABLE workouts ADD COLUMN routine_id uuid;
ALTER TABLE workouts ADD CONSTRAINT workouts_routine_fk FOREIGN KEY (owner_id, routine_id)
    REFERENCES routines DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX workouts_rotation ON workouts(owner_id, ended_at DESC) WHERE routine_id IS NOT NULL AND ended_at IS NOT NULL;

CREATE TABLE workout_targets (
    owner_id uuid NOT NULL,
    workout_id uuid NOT NULL,
    exercise_slug text NOT NULL,
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    position integer NOT NULL CHECK (position > 0),
    prescription jsonb NOT NULL CHECK (jsonb_typeof(prescription) = 'object'),
    PRIMARY KEY (owner_id, workout_id, exercise_slug, id),
    UNIQUE (owner_id, workout_id, exercise_slug, position),
    FOREIGN KEY (owner_id, workout_id, exercise_slug) REFERENCES workout_exercises ON DELETE CASCADE
);

CREATE TABLE workout_target_completions (
    owner_id uuid NOT NULL,
    workout_id uuid NOT NULL,
    exercise_slug text NOT NULL,
    target_id uuid NOT NULL,
    set_id uuid NOT NULL,
    PRIMARY KEY (owner_id, workout_id, exercise_slug, target_id),
    UNIQUE (owner_id, workout_id, exercise_slug, set_id),
    FOREIGN KEY (owner_id, workout_id, exercise_slug, target_id) REFERENCES workout_targets ON DELETE CASCADE,
    FOREIGN KEY (owner_id, workout_id, exercise_slug, set_id) REFERENCES workout_sets ON DELETE CASCADE
);

DO $policy$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['routines', 'routine_exercises', 'workout_targets', 'workout_target_completions'] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY workout_owner ON %I USING (owner_id = NULLIF(current_setting(''ironlytic.owner_id'', true), '''')::uuid) WITH CHECK (owner_id = NULLIF(current_setting(''ironlytic.owner_id'', true), '''')::uuid)', t);
    END LOOP;
END;
$policy$;
