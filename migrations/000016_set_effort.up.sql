ALTER TABLE workout_sets
    ADD COLUMN effort text CHECK (effort IN ('easy', 'just_right', 'hard'));
