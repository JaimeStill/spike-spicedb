--| tier: native
--| native: pg_advisory_xact_lock over a 64-bit hashtextextended key, released when the transaction
--| [native]: ends. Port: sp_getapplock with the Transaction owner (SQL Server), or a FOR UPDATE
--| [native]: row for each item on an engine whose named locks outlive the transaction (MySQL).
--| transaction: required
-- Takes the lock of the item with type and id for the rest of the transaction, waiting for the one
-- that holds it. The type seeds the id's hash, so equal ids of two types take two locks.
SELECT pg_advisory_xact_lock(hashtextextended({{id:text}}, hashtextextended({{type:text}}, 0)))
