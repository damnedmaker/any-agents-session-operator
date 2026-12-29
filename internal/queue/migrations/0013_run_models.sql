-- The tokens of a finished run by model. NULL is what a copy of the version before writes.
ALTER TABLE history ADD COLUMN models jsonb;
