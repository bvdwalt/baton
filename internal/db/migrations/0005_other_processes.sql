ALTER TABLE runs ADD COLUMN load_peak REAL;
ALTER TABLE runs ADD COLUMN swap_peak_mb REAL;
ALTER TABLE runs ADD COLUMN other_cores REAL;
ALTER TABLE runs ADD COLUMN other_cores_peak REAL;
ALTER TABLE runs ADD COLUMN other_programs TEXT;
