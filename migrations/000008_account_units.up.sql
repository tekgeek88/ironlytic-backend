ALTER TABLE users
    ADD COLUMN weight_unit text NOT NULL DEFAULT 'lb' CHECK (weight_unit IN ('lb', 'kg')),
    ADD COLUMN distance_unit text NOT NULL DEFAULT 'mi' CHECK (distance_unit IN ('mi', 'km'));
