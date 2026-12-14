-- Only the migration owner may write shared catalog entries. Keep the temporary
-- owner exemption and all catalog changes in the same transaction.
BEGIN;
ALTER TABLE exercise_catalog NO FORCE ROW LEVEL SECURITY;

INSERT INTO exercise_catalog
    (slug, name, category_id, movement, equipment_options, load_label, tracking_type, supports_side, measurement_hint)
VALUES
    ('cable-bicep-curl', 'Cable Biceps Curl', 'biceps', 'elbow-flexion',
     '[["cable machine"]]', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('cable-lateral-raise', 'Cable Lateral Raise', 'shoulders', 'lateral-raise',
     '[["cable machine"]]', 'lb', 'weight_reps', true, 'Use the stack weight and count reps per arm'),
    ('cable-face-pull', 'Cable Face Pull', 'shoulders', 'rear-delt-fly',
     '[["cable machine","rope attachment"]]', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('cable-pull-through', 'Cable Pull-Through', 'legs', 'hip-hinge',
     '[["cable machine","rope attachment"]]', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('cable-chest-press', 'Cable Chest Press', 'chest', 'horizontal-press',
     '[["functional trainer"]]', 'lb per side', 'weight_reps', false, 'Use the selected weight per side on a dual-stack trainer'),
    ('cable-woodchop', 'Cable Woodchop', 'abs-core', 'trunk-rotation',
     '[["cable machine"]]', 'lb', 'weight_reps', true, 'Use the stack weight and count reps per side'),
    ('cable-overhead-triceps-extension', 'Cable Overhead Triceps Extension', 'triceps', 'elbow-extension',
     '[["cable machine","rope attachment"]]', 'lb', 'weight_reps', false, 'Use the selected stack weight'),
    ('single-arm-cable-row', 'Single-Arm Cable Row', 'back', 'horizontal-pull',
     '[["cable machine"]]', 'lb', 'weight_reps', true, 'Use the stack weight and count reps per arm'),
    ('smith-machine-squat', 'Smith Machine Squat', 'legs', 'squat',
     '[["smith machine"]]', 'lb total', 'weight_reps', false, 'Include the machine’s starting resistance and all plates'),
    ('smith-machine-bench-press', 'Smith Machine Bench Press', 'chest', 'horizontal-press',
     '[["smith machine","bench"]]', 'lb total', 'weight_reps', false, 'Include the machine’s starting resistance and all plates'),
    ('smith-machine-romanian-deadlift', 'Smith Machine Romanian Deadlift', 'legs', 'hip-hinge',
     '[["smith machine"]]', 'lb total', 'weight_reps', false, 'Include the machine’s starting resistance and all plates'),
    ('smith-machine-shoulder-press', 'Smith Machine Shoulder Press', 'shoulders', 'vertical-press',
     '[["smith machine"]]', 'lb total', 'weight_reps', false, 'Include the machine’s starting resistance and all plates'),
    ('dip', 'Dip', 'triceps', 'dip',
     '[["dip station"]]', '', 'reps', false, 'Count bodyweight reps');

-- Expose both alternatives to the picker and to the planner. Keep each
-- attachment in its own required set. Dedicated row and pulldown stations
-- remain independent options, even on a rack that also has cable pulleys.
UPDATE exercise_catalog
SET equipment_options = equipment_options ||
    jsonb_build_array(jsonb_set(equipment_options->0, '{0}', '"functional trainer"'))
WHERE owner_id IS NULL AND equipment_options->0->>0 = 'cable machine'
    AND jsonb_array_length(equipment_options) = 1;
ALTER TABLE exercise_catalog FORCE ROW LEVEL SECURITY;
COMMIT;
