-- The groups: one row for each group the service knows, with the name people know it by, which no
-- other group has. SpiceDB holds each group's members, under the same id, and none is copied here.
-- The access log also takes each change to a membership from now on: its item is then the group, its
-- holder the member, and its role member, or null for a removal.
CREATE TABLE spike_group (
  id uuid NOT NULL,
  name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT spike_pk_group PRIMARY KEY (id),
  CONSTRAINT spike_uq_group_name UNIQUE (name)
);

ALTER TABLE spike_access_log
  DROP CONSTRAINT spike_cc_access_log_item_type,
  DROP CONSTRAINT spike_cc_access_log_role,
  ADD CONSTRAINT spike_cc_access_log_item_type CHECK (item_type IN ('directory', 'file', 'group')),
  ADD CONSTRAINT spike_cc_access_log_role CHECK (
    CASE item_type WHEN 'group' THEN role = 'member' ELSE role IN ('viewer', 'editor', 'owner') END
  );
