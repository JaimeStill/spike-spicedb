--| tier: standard
-- Removes the restriction of the directory with directory_id, so it inherits again. A directory
-- without a row is left as it is.
DELETE FROM spike_restricted_directory
WHERE directory_id = {{directory_id:uuid}}
