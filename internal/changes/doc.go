// Package changes runs the changes that span the tree in PostgreSQL and the
// relationships in SpiceDB, which share no transaction. Each commits to
// PostgreSQL first, with an event that names it, and SpiceDB is then written
// from what PostgreSQL records:
//
//   - Service creates a directory or a file, and restricts and unrestricts a
//     directory, built by New over the tree's database, a Tree, a Recorder,
//     and an Applier. Options holds its level limit, and MaxLevelLimit is the
//     greatest one.
//   - Tree is the record of the tree the Service reads and writes.
//   - Applier is what brings an item's relationships to its record,
//     go-access/postgres's Applier in a running program.
//   - Recorder is the event recorder each change emits its event through.
//   - State is the state function that Applier reads the record with: the
//     parent and access_parent a directory must and must not have, and the
//     parent a file must have.
//   - ErrRoot is the refusal to restrict or unrestrict the root.
//   - ErrTooDeep is the refusal to create a directory below the level limit.
//   - ErrUncertain is a change whose commit failed, so PostgreSQL may hold it.
//   - ErrNotApplied is a change PostgreSQL holds and SpiceDB may not.
//
// Each change takes a directory's version from its caller, the parent's for a
// create, and is refused when that directory has been moved, renamed, or
// marked for deletion since.
//
// The event's data is go-access/postgres's Change as JSON, the item and
// the relationships the change ended, so a change can be applied again from
// its event alone, as the relay package does. The composition root builds the
// recorder over the outbox.
//
// A change stopped between its two stores leaves SpiceDB as it was: after a
// restrict, the readers above are still allowed; after an unrestrict, they are
// still refused; and after a create, no one is allowed anything on the new
// item. The relay finishes it from its event. Running a restrict or an
// unrestrict again finishes it too, but a create's name is then taken.
//
// See docs/ontology.md
package changes
