--| tier: native
--| native: pg_advisory_xact_lock over one hashtextextended key, released when the transaction ends.
--| [native]: Port: sp_getapplock with the Transaction owner (SQL Server), or a FOR UPDATE row kept
--| [native]: for the purpose on an engine whose named locks outlive the transaction (MySQL).
--| transaction: required
-- Takes the one lock that every change to the root's grants holds until it commits, waiting for the
-- transaction that has it.
SELECT pg_advisory_xact_lock(hashtextextended('spike_root_owners', 0))
