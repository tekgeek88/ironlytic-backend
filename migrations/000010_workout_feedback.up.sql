-- Preserve every saved routine, including earlier same-name copies.
ALTER TABLE routines NO FORCE ROW LEVEL SECURITY;
DO $$
DECLARE
    duplicate record;
    candidate text;
    suffix text;
    n integer;
BEGIN
    FOR duplicate IN
        SELECT * FROM (
            SELECT owner_id,id,name,position,row_number() OVER (
                PARTITION BY owner_id,lower(btrim(name)) ORDER BY position
            ) AS occurrence FROM routines
        ) ranked WHERE occurrence > 1 ORDER BY position
    LOOP
        n := duplicate.occurrence;
        LOOP
            suffix := ' (' || n || ')';
            candidate := left(btrim(duplicate.name),120-length(suffix)) || suffix;
            EXIT WHEN NOT EXISTS (SELECT FROM routines
                WHERE owner_id=duplicate.owner_id AND lower(btrim(name))=lower(candidate));
            n := n + 1;
        END LOOP;
        UPDATE routines SET name=candidate WHERE owner_id=duplicate.owner_id AND id=duplicate.id;
    END LOOP;
END $$;
ALTER TABLE routines FORCE ROW LEVEL SECURITY;
CREATE UNIQUE INDEX routines_owner_name ON routines(owner_id,lower(btrim(name)));
ALTER TABLE routines ADD COLUMN revision integer NOT NULL DEFAULT 1,
    ADD COLUMN last_update_id uuid;
-- Deleting a template detaches its workouts while preserving their snapshots and logs.
ALTER TABLE workouts DROP CONSTRAINT workouts_routine_fk,
    ADD CONSTRAINT workouts_routine_fk FOREIGN KEY (owner_id,routine_id)
    REFERENCES routines ON DELETE SET NULL (routine_id) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE workout_sets ADD COLUMN timed_started_at timestamptz,
    ADD COLUMN logged_at timestamptz, ADD COLUMN rest_before_sec integer;
ALTER TABLE workout_sets ALTER COLUMN logged_at SET DEFAULT clock_timestamp();

CREATE TABLE workout_set_timers (
    owner_id uuid NOT NULL, workout_id uuid NOT NULL, exercise_slug text NOT NULL,
    set_id uuid NOT NULL, target_id uuid, kind text NOT NULL CHECK (kind IN ('normal','warmup')),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    stopped_at timestamptz,
    PRIMARY KEY (owner_id,workout_id),
    FOREIGN KEY (owner_id,workout_id,exercise_slug) REFERENCES workout_exercises ON DELETE CASCADE,
    FOREIGN KEY (owner_id,workout_id,exercise_slug,target_id) REFERENCES workout_targets ON DELETE CASCADE
);
ALTER TABLE workout_set_timers ENABLE ROW LEVEL SECURITY;
ALTER TABLE workout_set_timers FORCE ROW LEVEL SECURITY;
CREATE POLICY workout_owner ON workout_set_timers
    USING (owner_id = NULLIF(current_setting('ironlytic.owner_id',true),'')::uuid)
    WITH CHECK (owner_id = NULLIF(current_setting('ironlytic.owner_id',true),'')::uuid);
