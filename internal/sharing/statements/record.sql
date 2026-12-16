--| tier: standard
--| transaction: required
-- Adds one entry to the access log: changed_by gave the holder the role on the item, or, with no
-- role, revoked what the holder had there. A membership's item is the group. The entry's seq places
-- it after every entry added before.
INSERT INTO spike_access_log (item_type, item_id, holder_type, holder_id, role, changed_by)
VALUES ({{item_type}}, {{item_id:uuid}}, {{holder_type}}, {{holder_id}}, NULLIF({{role:text}}, ''), {{changed_by}})
