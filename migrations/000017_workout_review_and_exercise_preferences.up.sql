ALTER TABLE workouts
    ADD COLUMN effort text CHECK (effort IN ('easy', 'just_right', 'hard')),
    ADD COLUMN note text NOT NULL DEFAULT '' CHECK (char_length(note) <= 1000);

-- Keep a merged source out of the archive picker and subsequent exports.
-- This is a tombstone, not a path to follow for exercise lookups.
ALTER TABLE exercise_catalog ADD COLUMN merged_into text
    CHECK (merged_into IS NULL OR (archived AND owner_id IS NOT NULL AND merged_into <> slug));

CREATE TABLE exercise_preferences (
    owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    exercise_slug text NOT NULL REFERENCES exercise_catalog(slug) ON DELETE CASCADE,
    favorite boolean NOT NULL DEFAULT false,
    aliases text[] NOT NULL DEFAULT '{}' CHECK (
        cardinality(aliases) <= 12 AND coalesce(array_ndims(aliases), 1) = 1
        AND array_position(aliases, NULL) IS NULL
    ),
    PRIMARY KEY (owner_id, exercise_slug)
);

CREATE TRIGGER exercise_preference_owner BEFORE INSERT OR UPDATE OF owner_id, exercise_slug ON exercise_preferences
    FOR EACH ROW EXECUTE FUNCTION guard_exercise_owner();
ALTER TABLE exercise_preferences ENABLE ROW LEVEL SECURITY;
ALTER TABLE exercise_preferences FORCE ROW LEVEL SECURITY;
CREATE POLICY preference_owner ON exercise_preferences FOR ALL
    USING (owner_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid)
    WITH CHECK (owner_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid);
