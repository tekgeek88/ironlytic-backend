CREATE TABLE exercise_catalog (
    slug text PRIMARY KEY,
    name text NOT NULL,
    category text NOT NULL,
    load_label text NOT NULL
);
INSERT INTO exercise_catalog VALUES
    ('hammer-curl', 'Hammer Curl', 'Biceps', 'lb per hand'),
    ('barbell-bicep-curl', 'Barbell Bicep Curl', 'Biceps', 'lb total'),
    ('concentration-curl', 'Concentration Curl', 'Biceps', 'lb per hand'),
    ('dumbbell-bicep-curl', 'Dumbbell Bicep Curl', 'Biceps', 'lb per hand'),
    ('ez-bar-bicep-curl', 'EZ Bar Bicep Curl', 'Biceps', 'lb total'),
    ('bench-press', 'Bench Press', 'Chest', 'lb total'),
    ('lat-pulldown', 'Lat Pulldown', 'Back', 'lb'),
    ('goblet-squat', 'Goblet Squat', 'Legs', 'lb total'),
    ('dumbbell-shoulder-press', 'Dumbbell Shoulder Press', 'Shoulders', 'lb per hand');

CREATE TABLE workouts (
    owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id uuid NOT NULL,
    title text NOT NULL CHECK (length(title) BETWEEN 1 AND 120),
    started_at timestamptz NOT NULL,
    local_day date NOT NULL,
    time_zone text NOT NULL DEFAULT 'UTC',
    ended_at timestamptz CHECK (ended_at >= started_at),
    body_weight_lb numeric(6,2) CHECK (body_weight_lb > 0),
    PRIMARY KEY (owner_id, id)
);
CREATE UNIQUE INDEX workouts_one_active ON workouts(owner_id) WHERE ended_at IS NULL;
CREATE INDEX workouts_log ON workouts(owner_id, started_at DESC);

CREATE TABLE workout_exercises (
    owner_id uuid NOT NULL,
    workout_id uuid NOT NULL,
    exercise_slug text NOT NULL REFERENCES exercise_catalog(slug),
    position bigint GENERATED ALWAYS AS IDENTITY,
    PRIMARY KEY (owner_id, workout_id, exercise_slug),
    FOREIGN KEY (owner_id, workout_id) REFERENCES workouts ON DELETE CASCADE
);
CREATE TABLE workout_sets (
    owner_id uuid NOT NULL,
    workout_id uuid NOT NULL,
    exercise_slug text NOT NULL,
    id uuid NOT NULL,
    position bigint GENERATED ALWAYS AS IDENTITY,
    weight_lb numeric(7,2) NOT NULL CHECK (weight_lb >= 0),
    reps integer NOT NULL CHECK (reps BETWEEN 1 AND 999),
    kind text NOT NULL CHECK (kind IN ('normal','warmup')),
    note text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    revision integer NOT NULL DEFAULT 1,
    PRIMARY KEY (owner_id, workout_id, exercise_slug, id),
    FOREIGN KEY (owner_id, workout_id, exercise_slug) REFERENCES workout_exercises ON DELETE CASCADE
);
CREATE INDEX workout_sets_progress ON workout_sets(owner_id, exercise_slug, workout_id);

DO $policy$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['workouts','workout_exercises','workout_sets'] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY workout_owner ON %I USING (owner_id = NULLIF(current_setting(''ironlytic.owner_id'', true), '''')::uuid) WITH CHECK (owner_id = NULLIF(current_setting(''ironlytic.owner_id'', true), '''')::uuid)', t);
    END LOOP;
END;
$policy$;
