-- The access log: one row for each change the service made to a grant, saying who made it, on what
-- item, to which holder, and when. A null role is a revoke. Rows are only ever added. The newest row
-- for a holder on an item, by seq, is what SpiceDB must hold between the two; no row means that the
-- service never changed that grant, so SpiceDB's stays as it is. The item has no foreign key,
-- because it is a directory or a file, and its log outlives it.
CREATE TABLE spike_access_log (
  seq bigint GENERATED ALWAYS AS IDENTITY,
  item_type text NOT NULL,
  item_id uuid NOT NULL,
  holder_type text NOT NULL,
  holder_id text NOT NULL,
  role text,
  changed_by text NOT NULL,
  changed_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT spike_pk_access_log PRIMARY KEY (seq),
  CONSTRAINT spike_cc_access_log_item_type CHECK (item_type IN ('directory', 'file')),
  CONSTRAINT spike_cc_access_log_holder_type CHECK (holder_type IN ('user', 'group')),
  CONSTRAINT spike_cc_access_log_role CHECK (role IN ('viewer', 'editor', 'owner'))
);

CREATE INDEX spike_ix_access_log_newest ON spike_access_log (item_id, item_type, holder_type, holder_id, seq DESC);
