-- The nested groups: one row for each group that is directly inside another, member_id inside
-- group_id. PostgreSQL decides which groups are nested, and SpiceDB's member relationships between
-- groups are derived from these rows, as its parent relationships are from the tree. A group's
-- users are SpiceDB's alone, and none is here. No row puts a group inside itself; the groups
-- package checks that none does so through others, and that no chain is too long. Deleting either
-- group deletes the row.
CREATE TABLE spike_nested_group (
  group_id uuid NOT NULL,
  member_id uuid NOT NULL,
  CONSTRAINT spike_pk_nested_group PRIMARY KEY (group_id, member_id),
  CONSTRAINT spike_fk_nested_group_group FOREIGN KEY (group_id) REFERENCES spike_group (id) ON DELETE CASCADE,
  CONSTRAINT spike_fk_nested_group_member FOREIGN KEY (member_id) REFERENCES spike_group (id) ON DELETE CASCADE,
  CONSTRAINT spike_cc_nested_group_not_itself CHECK (group_id <> member_id)
);

CREATE INDEX spike_ix_nested_group_member ON spike_nested_group (member_id);
