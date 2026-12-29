ALTER TABLE runs ADD COLUMN comparison TEXT;
ALTER TABLE runs ADD COLUMN queue TEXT;
-- Other queues that ran something at the same time.
ALTER TABLE runs ADD COLUMN busy TEXT;
