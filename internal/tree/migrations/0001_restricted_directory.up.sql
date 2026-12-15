-- The restricted directories: one row for each directory that does not inherit access from the
-- directory above it, keyed to its blobfs directory. A directory without a row inherits. The row
-- records the restriction alone: SpiceDB holds the relationships that decide access, and none is
-- copied here. The root has nothing above it to inherit from, so it is never recorded. Deleting the
-- directory in blobfs deletes its row.
CREATE TABLE spike_restricted_directory (
  directory_id uuid NOT NULL,
  restricted_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT spike_pk_restricted_directory PRIMARY KEY (directory_id),
  CONSTRAINT spike_fk_restricted_directory_directory FOREIGN KEY (directory_id) REFERENCES blobfs_directory (id) ON DELETE CASCADE,
  CONSTRAINT spike_cc_restricted_directory_not_root CHECK (directory_id <> '00000000-0000-0000-0000-000000000000')
);
