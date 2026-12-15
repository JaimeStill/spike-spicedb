// Package changes runs the changes that span the tree in PostgreSQL and the
// relationships in SpiceDB, which share no transaction. Each commits to
// PostgreSQL first, with an event that names it, and SpiceDB is then written
// from what PostgreSQL records:
//
//   - Service restricts and unrestricts a directory, built by New over the
//     tree's database, a Tree, a Recorder, and an Applier.
//   - Tree is the record of the tree the Service reads and writes.
//   - Applier is what brings a directory's relationships to its record,
//     go-access/postgres's Applier in a running program.
//   - Recorder is the event recorder each change emits its event through.
//   - State is the state function that Applier reads the record with: the
//     parent and access_parent a directory must and must not have.
//   - ErrRoot is the refusal to restrict or unrestrict the root.
//   - ErrUncertain is a change whose commit failed, so PostgreSQL may hold it.
//   - ErrNotApplied is a change PostgreSQL holds and SpiceDB may not.
//
// Each change takes the directory's version from its caller, and is refused
// when the directory has been moved, renamed, or marked for deletion since.
//
// The event's data is go-access/postgres's Change as JSON, the directory and
// the relationships the change ended, so a change can be applied again from
// its event alone, as the relay package does. The composition root builds the
// recorder over the outbox.
//
// A change stopped between its two stores leaves SpiceDB as it was: after a
// restrict, the readers above are still allowed, and after an unrestrict,
// still refused. The relay finishes it from its event, and since each repeats
// safely, so does running it again.
//
// See docs/ontology.md
package changes
