ALTER TABLE workouts ADD COLUMN body_weight_lb numeric(6,2) CHECK (body_weight_lb > 0);
