CREATE TABLE exercise_categories (
    id text PRIMARY KEY,
    name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    owner_id uuid REFERENCES users ON DELETE CASCADE,
    archived boolean NOT NULL DEFAULT false
);
INSERT INTO exercise_categories(id, name) VALUES
    ('abs-core','Abs & Core'), ('back','Back'), ('biceps','Biceps'), ('cardio','Cardio'),
    ('chest','Chest'), ('legs','Legs'), ('shoulders','Shoulders'), ('triceps','Triceps');

-- Retain any categories manually added to the former catalog.
INSERT INTO exercise_categories(id, name)
SELECT 'legacy-' || gen_random_uuid()::text, names.category
FROM (SELECT DISTINCT category FROM exercise_catalog) names
WHERE NOT EXISTS (SELECT FROM exercise_categories c WHERE c.name=names.category);

ALTER TABLE exercise_catalog
    ADD COLUMN owner_id uuid REFERENCES users ON DELETE CASCADE,
    ADD COLUMN category_id text REFERENCES exercise_categories(id),
    ADD COLUMN archived boolean NOT NULL DEFAULT false,
    ADD COLUMN tracking_type text NOT NULL DEFAULT 'weight_reps'
        CHECK (tracking_type IN ('weight_reps','reps','duration','cardio')),
    ADD COLUMN supports_side boolean NOT NULL DEFAULT false,
    ADD COLUMN measurement_hint text NOT NULL DEFAULT '';
UPDATE exercise_catalog e SET category_id=c.id FROM exercise_categories c WHERE c.name=e.category;
ALTER TABLE exercise_catalog ALTER COLUMN category_id SET NOT NULL, DROP COLUMN category;

-- Seed the approved shared definitions, retaining all existing stable slugs.
INSERT INTO exercise_catalog(slug, name, category_id, load_label, tracking_type, supports_side, measurement_hint)
VALUES
    ('crunch', 'Crunch', 'abs-core', '', 'reps', false, 'Count completed crunches'),
    ('reverse-crunch', 'Reverse Crunch', 'abs-core', '', 'reps', false, 'Count completed reverse crunches'),
    ('kneeling-cable-crunch', 'Kneeling Cable Crunch', 'abs-core', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('forearm-plank', 'Forearm Plank', 'abs-core', '', 'duration', false, 'Record hold time in seconds'),
    ('side-plank', 'Side Plank', 'abs-core', '', 'duration', true, 'Record one hold per side in seconds'),
    ('lat-pulldown', 'Lat Pulldown', 'back', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('seated-cable-row', 'Seated Cable Row', 'back', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('one-arm-dumbbell-row', 'One-Arm Dumbbell Row', 'back', 'lb per hand', 'weight_reps', true, 'Use one dumbbell''s weight and count reps per arm'),
    ('bent-over-barbell-row', 'Bent-Over Barbell Row', 'back', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('pull-up', 'Pull-Up', 'back', '', 'reps', false, 'Count bodyweight reps'),
    ('barbell-bicep-curl', 'Barbell Biceps Curl', 'biceps', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('dumbbell-bicep-curl', 'Dumbbell Biceps Curl', 'biceps', 'lb per hand', 'weight_reps', false, 'Use the weight per hand and reps per arm for the palms-up curl'),
    ('ez-bar-bicep-curl', 'EZ-Bar Biceps Curl', 'biceps', 'lb total', 'weight_reps', false, 'Include the EZ bar and all plates'),
    ('hammer-curl', 'Hammer Curl', 'biceps', 'lb per hand', 'weight_reps', false, 'Use the dumbbell weight per hand and reps per arm'),
    ('concentration-curl', 'Concentration Curl', 'biceps', 'lb per hand', 'weight_reps', true, 'Use one dumbbell''s weight and count reps per arm'),
    ('outdoor-walk', 'Outdoor Walk', 'cardio', '', 'cardio', false, 'Record elapsed time and optionally distance traveled'),
    ('treadmill-walk', 'Treadmill Walk', 'cardio', '', 'cardio', false, 'Record elapsed time and optionally treadmill distance'),
    ('outdoor-run', 'Outdoor Run', 'cardio', '', 'cardio', false, 'Record elapsed time and optionally distance traveled'),
    ('treadmill-run', 'Treadmill Run', 'cardio', '', 'cardio', false, 'Record elapsed time and optionally treadmill distance'),
    ('stationary-bike', 'Stationary Bike', 'cardio', '', 'cardio', false, 'Record elapsed time and optionally the distance displayed'),
    ('rowing-machine', 'Rowing Machine', 'cardio', '', 'cardio', false, 'Record elapsed time and optionally meters rowed'),
    ('bench-press', 'Barbell Bench Press', 'chest', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('dumbbell-bench-press', 'Dumbbell Bench Press', 'chest', 'lb per hand', 'weight_reps', false, 'Use the weight per hand'),
    ('incline-dumbbell-press', 'Incline Dumbbell Press', 'chest', 'lb per hand', 'weight_reps', false, 'Use the weight per hand'),
    ('cable-chest-fly', 'Cable Chest Fly', 'chest', 'lb per side', 'weight_reps', false, 'Use the selected weight per side on a dual-stack machine'),
    ('push-up', 'Push-Up', 'chest', '', 'reps', false, 'Count bodyweight reps'),
    ('goblet-squat', 'Goblet Squat', 'legs', 'lb total', 'weight_reps', false, 'Use the weight of the single dumbbell or kettlebell'),
    ('barbell-back-squat', 'Barbell Back Squat', 'legs', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('conventional-barbell-deadlift', 'Conventional Barbell Deadlift', 'legs', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('barbell-romanian-deadlift', 'Barbell Romanian Deadlift', 'legs', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('leg-press', 'Leg Press', 'legs', 'lb', 'weight_reps', false, 'Record stack setting or plates added and use the same machine for comparison'),
    ('seated-leg-curl', 'Seated Leg Curl', 'legs', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('leg-extension', 'Leg Extension', 'legs', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('dumbbell-reverse-lunge', 'Dumbbell Reverse Lunge', 'legs', 'lb per hand', 'weight_reps', true, 'Use the weight per hand and reps per leg'),
    ('barbell-hip-thrust', 'Barbell Hip Thrust', 'legs', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('standing-calf-raise-machine', 'Standing Calf Raise Machine', 'legs', 'lb', 'weight_reps', false, 'Record the selected weight or plates added'),
    ('dumbbell-shoulder-press', 'Dumbbell Shoulder Press', 'shoulders', 'lb per hand', 'weight_reps', false, 'Use the weight per hand'),
    ('barbell-overhead-press', 'Barbell Overhead Press', 'shoulders', 'lb total', 'weight_reps', false, 'Include the bar and all plates'),
    ('dumbbell-lateral-raise', 'Dumbbell Lateral Raise', 'shoulders', 'lb per hand', 'weight_reps', false, 'Use the weight per hand'),
    ('dumbbell-reverse-fly', 'Dumbbell Reverse Fly', 'shoulders', 'lb per hand', 'weight_reps', false, 'Use the weight per hand'),
    ('rope-triceps-pushdown', 'Rope Triceps Pushdown', 'triceps', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('overhead-dumbbell-triceps-extension', 'Overhead Dumbbell Triceps Extension', 'triceps', 'lb total', 'weight_reps', false, 'Use the weight of one dumbbell held in both hands'),
    ('lying-ez-bar-triceps-extension', 'Lying EZ-Bar Triceps Extension', 'triceps', 'lb total', 'weight_reps', false, 'Include the EZ bar and all plates'),
    ('close-grip-bench-press', 'Close-Grip Bench Press', 'triceps', 'lb total', 'weight_reps', false, 'Include the bar and all plates')
ON CONFLICT (slug) DO UPDATE SET
    name=EXCLUDED.name, category_id=EXCLUDED.category_id, load_label=EXCLUDED.load_label,
    tracking_type=EXCLUDED.tracking_type, supports_side=EXCLUDED.supports_side,
    measurement_hint=EXCLUDED.measurement_hint;

CREATE INDEX exercise_catalog_category ON exercise_catalog(category_id);
CREATE INDEX exercise_catalog_owner ON exercise_catalog(owner_id);
CREATE INDEX exercise_categories_owner ON exercise_categories(owner_id);

DO $policies$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['exercise_categories','exercise_catalog'] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY catalog_read ON %I FOR SELECT USING (owner_id IS NULL OR owner_id = NULLIF(current_setting(''ironlytic.owner_id'', true), '''')::uuid)', t);
        EXECUTE format('CREATE POLICY catalog_write ON %I FOR ALL USING (owner_id = NULLIF(current_setting(''ironlytic.owner_id'', true), '''')::uuid) WITH CHECK (owner_id = NULLIF(current_setting(''ironlytic.owner_id'', true), '''')::uuid)', t);
    END LOOP;
END;
$policies$;

CREATE FUNCTION guard_catalog_ownership_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM NEW.owner_id THEN
        RAISE EXCEPTION 'A catalog definition cannot change owners' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER category_owner_immutable BEFORE UPDATE OF owner_id ON exercise_categories
    FOR EACH ROW EXECUTE FUNCTION guard_catalog_ownership_change();
CREATE TRIGGER exercise_owner_immutable BEFORE UPDATE OF owner_id ON exercise_catalog
    FOR EACH ROW EXECUTE FUNCTION guard_catalog_ownership_change();

CREATE FUNCTION guard_exercise_category_owner() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM exercise_categories WHERE id=NEW.category_id AND (owner_id IS NULL OR owner_id=NEW.owner_id)) THEN
        RAISE EXCEPTION 'Category is unavailable' USING ERRCODE='23503';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER exercise_category_owner BEFORE INSERT OR UPDATE OF owner_id,category_id ON exercise_catalog
    FOR EACH ROW EXECUTE FUNCTION guard_exercise_category_owner();

-- Stable exercise slugs may refer to a shared definition or one belonging to the same owner.
CREATE FUNCTION guard_exercise_owner() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM exercise_catalog WHERE slug=NEW.exercise_slug AND (owner_id IS NULL OR owner_id=NEW.owner_id)) THEN
        RAISE EXCEPTION 'Exercise is unavailable' USING ERRCODE='23503';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER workout_exercise_owner BEFORE INSERT OR UPDATE OF owner_id,exercise_slug ON workout_exercises
    FOR EACH ROW EXECUTE FUNCTION guard_exercise_owner();
