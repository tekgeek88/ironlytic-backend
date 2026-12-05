BEGIN;
ALTER TABLE exercise_catalog DISABLE ROW LEVEL SECURITY;
ALTER TABLE exercise_categories DISABLE ROW LEVEL SECURITY;
-- The old schema cannot keep private definitions private. Reject a lossy downgrade.
DO $guard$
BEGIN
    IF EXISTS (SELECT FROM exercise_catalog WHERE owner_id IS NOT NULL)
       OR EXISTS (SELECT FROM exercise_categories WHERE owner_id IS NOT NULL) THEN
        RAISE EXCEPTION 'Cannot downgrade an exercise library containing private definitions';
    END IF;
END;
$guard$;

DROP TRIGGER workout_exercise_owner ON workout_exercises;
DROP FUNCTION guard_exercise_owner();
DROP TRIGGER exercise_category_owner ON exercise_catalog;
DROP FUNCTION guard_exercise_category_owner();
DROP TRIGGER exercise_owner_immutable ON exercise_catalog;
DROP TRIGGER category_owner_immutable ON exercise_categories;
DROP FUNCTION guard_catalog_ownership_change();

ALTER TABLE exercise_catalog ADD COLUMN category text;
UPDATE exercise_catalog e SET category=c.name FROM exercise_categories c WHERE c.id=e.category_id;
-- Existing workout references prevent removal of any in-use definition.
DELETE FROM exercise_catalog WHERE slug IN (
    'crunch',
    'reverse-crunch',
    'kneeling-cable-crunch',
    'forearm-plank',
    'side-plank',
    'seated-cable-row',
    'one-arm-dumbbell-row',
    'bent-over-barbell-row',
    'pull-up',
    'outdoor-walk',
    'treadmill-walk',
    'outdoor-run',
    'treadmill-run',
    'stationary-bike',
    'rowing-machine',
    'dumbbell-bench-press',
    'incline-dumbbell-press',
    'cable-chest-fly',
    'push-up',
    'barbell-back-squat',
    'conventional-barbell-deadlift',
    'barbell-romanian-deadlift',
    'leg-press',
    'seated-leg-curl',
    'leg-extension',
    'dumbbell-reverse-lunge',
    'barbell-hip-thrust',
    'standing-calf-raise-machine',
    'barbell-overhead-press',
    'dumbbell-lateral-raise',
    'dumbbell-reverse-fly',
    'rope-triceps-pushdown',
    'overhead-dumbbell-triceps-extension',
    'lying-ez-bar-triceps-extension',
    'close-grip-bench-press'
);
UPDATE exercise_catalog e SET name=original.name FROM (VALUES
    ('hammer-curl','Hammer Curl'),
    ('barbell-bicep-curl','Barbell Bicep Curl'),
    ('concentration-curl','Concentration Curl'),
    ('dumbbell-bicep-curl','Dumbbell Bicep Curl'),
    ('ez-bar-bicep-curl','EZ Bar Bicep Curl'),
    ('bench-press','Bench Press'),
    ('lat-pulldown','Lat Pulldown'),
    ('goblet-squat','Goblet Squat'),
    ('dumbbell-shoulder-press','Dumbbell Shoulder Press')
) AS original(slug,name) WHERE e.slug=original.slug;
DROP POLICY catalog_write ON exercise_catalog;
DROP POLICY catalog_read ON exercise_catalog;
ALTER TABLE exercise_catalog
    ALTER COLUMN category SET NOT NULL,
    DROP COLUMN owner_id, DROP COLUMN category_id, DROP COLUMN archived,
    DROP COLUMN tracking_type, DROP COLUMN supports_side, DROP COLUMN measurement_hint;
DROP TABLE exercise_categories;
COMMIT;
