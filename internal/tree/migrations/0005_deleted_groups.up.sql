-- The deleted groups whose cleanup in SpiceDB isn't finished: one row for each, added by the
-- statement that deletes the group's own row, and removed once the sweeper has cleared what SpiceDB
-- holds about the group. deleted_at is when the row was added, not when its transaction began, which
-- can be long before, because a delete waits for the changes that name its group. The id is a group
-- that no longer exists, so it has no foreign key.
CREATE TABLE spike_deleted_group (
  group_id uuid NOT NULL,
  deleted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  CONSTRAINT spike_pk_deleted_group PRIMARY KEY (group_id)
);
