-- Forgets every group and every recorded change to a membership. SpiceDB keeps the memberships
-- themselves.
DELETE FROM spike_access_log WHERE item_type = 'group';

ALTER TABLE spike_access_log
  DROP CONSTRAINT spike_cc_access_log_item_type,
  DROP CONSTRAINT spike_cc_access_log_role,
  ADD CONSTRAINT spike_cc_access_log_item_type CHECK (item_type IN ('directory', 'file')),
  ADD CONSTRAINT spike_cc_access_log_role CHECK (role IN ('viewer', 'editor', 'owner'));

DROP TABLE spike_group;
