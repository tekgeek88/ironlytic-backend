-- For an application rollback leave the additive catalog in place. Only
-- remove the definitions when no account depends on the new capabilities.
BEGIN;
-- Resolve deferred workout and routine references before restoring forced RLS.
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE exercise_catalog NO FORCE ROW LEVEL SECURITY;
ALTER TABLE training_preferences NO FORCE ROW LEVEL SECURITY;
ALTER TABLE exercise_preferences NO FORCE ROW LEVEL SECURITY;
ALTER TABLE training_exercise_choices NO FORCE ROW LEVEL SECURITY;
DO $restore$
DECLARE
    additions text[] := ARRAY[
        'cable-bicep-curl', 'cable-lateral-raise', 'cable-face-pull',
        'cable-pull-through', 'cable-chest-press', 'cable-woodchop',
        'cable-overhead-triceps-extension', 'single-arm-cable-row',
        'smith-machine-squat', 'smith-machine-bench-press',
        'smith-machine-romanian-deadlift', 'smith-machine-shoulder-press', 'dip'
    ];
BEGIN
    -- Routine and workout references already have restrictive foreign keys.
    -- Guard cascading preferences and plain-text references separately.
    IF EXISTS (SELECT FROM training_preferences WHERE equipment && ARRAY['functional trainer','smith machine','dip station'])
       OR EXISTS (SELECT FROM training_exercise_choices WHERE exercise_slug=ANY(additions))
       OR EXISTS (SELECT FROM exercise_preferences WHERE exercise_slug=ANY(additions))
       OR EXISTS (SELECT FROM exercise_catalog WHERE merged_into=ANY(additions)) THEN
        RAISE EXCEPTION 'Home gym equipment or exercises are in use. Keep the catalog and roll back only the application.';
    END IF;
    DELETE FROM exercise_catalog WHERE owner_id IS NULL AND slug=ANY(additions);
END;
$restore$;
UPDATE exercise_catalog SET equipment_options = equipment_options - 1
WHERE owner_id IS NULL AND equipment_options->0->>0 = 'cable machine'
    AND equipment_options->1->>0 = 'functional trainer';
ALTER TABLE training_exercise_choices FORCE ROW LEVEL SECURITY;
ALTER TABLE exercise_preferences FORCE ROW LEVEL SECURITY;
ALTER TABLE training_preferences FORCE ROW LEVEL SECURITY;
ALTER TABLE exercise_catalog FORCE ROW LEVEL SECURITY;
COMMIT;
