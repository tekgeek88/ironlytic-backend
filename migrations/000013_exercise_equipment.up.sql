-- Each option lists items needed together. Any complete option is sufficient.
-- NULL is unclassified. [[]] explicitly requires no equipment.
ALTER TABLE exercise_catalog ADD COLUMN movement text, ADD COLUMN equipment_options jsonb
    CHECK (jsonb_typeof(equipment_options) = 'array' AND jsonb_array_length(equipment_options) > 0);

ALTER TABLE exercise_catalog NO FORCE ROW LEVEL SECURITY;
UPDATE exercise_catalog e SET movement=m.pattern, equipment_options=m.options::jsonb
FROM (VALUES
    ('crunch','trunk-flexion','[[]]'),
    ('reverse-crunch','trunk-flexion','[[]]'),
    ('kneeling-cable-crunch','trunk-flexion','[["cable machine","rope attachment"]]'),
    ('forearm-plank','front-plank','[[]]'),
    ('side-plank','side-plank','[[]]'),
    ('lat-pulldown','vertical-pull','[["lat pulldown machine"]]'),
    ('pull-up','vertical-pull','[["pull-up bar"]]'),
    ('seated-cable-row','horizontal-pull','[["cable row machine"]]'),
    ('one-arm-dumbbell-row','horizontal-pull','[["dumbbells"]]'),
    ('bent-over-barbell-row','horizontal-pull','[["barbell"]]'),
    ('barbell-bicep-curl','elbow-flexion','[["barbell"]]'),
    ('dumbbell-bicep-curl','elbow-flexion','[["dumbbells"]]'),
    ('ez-bar-bicep-curl','elbow-flexion','[["ez bar"]]'),
    ('hammer-curl','elbow-flexion','[["dumbbells"]]'),
    ('concentration-curl','elbow-flexion','[["dumbbells","bench"]]'),
    ('outdoor-walk','walk','[[]]'),
    ('treadmill-walk','walk','[["treadmill"]]'),
    ('outdoor-run','run','[[]]'),
    ('treadmill-run','run','[["treadmill"]]'),
    ('stationary-bike','cycle','[["stationary bike"]]'),
    ('rowing-machine','row-cardio','[["rowing machine"]]'),
    ('bench-press','horizontal-press','[["barbell","bench","rack"]]'),
    ('dumbbell-bench-press','horizontal-press','[["dumbbells","bench"]]'),
    ('incline-dumbbell-press','horizontal-press','[["dumbbells","adjustable bench"]]'),
    ('cable-chest-fly','chest-fly','[["cable machine"]]'),
    ('push-up','horizontal-press','[[]]'),
    ('goblet-squat','squat','[["dumbbells"],["kettlebell"]]'),
    ('barbell-back-squat','squat','[["barbell","rack"]]'),
    ('conventional-barbell-deadlift','hip-hinge','[["barbell"]]'),
    ('barbell-romanian-deadlift','hip-hinge','[["barbell"]]'),
    ('leg-press','squat','[["leg press machine"]]'),
    ('seated-leg-curl','knee-flexion','[["leg curl machine"]]'),
    ('leg-extension','knee-extension','[["leg extension machine"]]'),
    ('dumbbell-reverse-lunge','lunge','[["dumbbells"]]'),
    ('barbell-hip-thrust','hip-thrust','[["barbell","bench"]]'),
    ('standing-calf-raise-machine','calf-raise','[["calf raise machine"]]'),
    ('dumbbell-shoulder-press','vertical-press','[["dumbbells"]]'),
    ('barbell-overhead-press','vertical-press','[["barbell"]]'),
    ('dumbbell-lateral-raise','lateral-raise','[["dumbbells"]]'),
    ('dumbbell-reverse-fly','reverse-fly','[["dumbbells"]]'),
    ('rope-triceps-pushdown','elbow-extension','[["cable machine","rope attachment"]]'),
    ('overhead-dumbbell-triceps-extension','elbow-extension','[["dumbbells"]]'),
    ('lying-ez-bar-triceps-extension','elbow-extension','[["ez bar","bench"]]'),
    ('close-grip-bench-press','horizontal-press','[["barbell","bench","rack"]]')
) m(slug,pattern,options) WHERE e.slug=m.slug AND e.owner_id IS NULL;
ALTER TABLE exercise_catalog FORCE ROW LEVEL SECURITY;

CREATE FUNCTION equipment_matches(options jsonb, available text[]) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
    SELECT available IS NULL OR EXISTS (
        SELECT FROM jsonb_array_elements(options) AS alternative(items)
        WHERE ARRAY(SELECT jsonb_array_elements_text(items)) <@
            CASE WHEN 'adjustable bench'=ANY(available) THEN array_append(available,'bench') ELSE available END
    )
$$;
