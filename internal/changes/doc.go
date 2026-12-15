// Package changes runs the changes that span the tree in PostgreSQL and the
// relationships in SpiceDB, which share no transaction, each in the order
// that leaves less access, never more, when it stops partway:
//
//   - Service restricts and unrestricts a directory, built by New.
//   - Tree is the record of the tree the Service reads and writes, and
//     Authority the access authority it writes.
//   - ErrRoot is the refusal to restrict or unrestrict the root.
//
// A restrict removes the directory's access_parent in SpiceDB first, then
// records the restriction in PostgreSQL. An unrestrict removes the record
// in PostgreSQL first, then adds access_parent in SpiceDB last. Each
// repeats safely, so a change stopped partway is finished by running it
// again.
// See docs/ontology.md
package changes
