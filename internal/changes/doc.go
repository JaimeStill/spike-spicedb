// Package changes runs the changes that span the tree in PostgreSQL and the
// relationships in SpiceDB, which share no transaction. Each commits to
// PostgreSQL first, with an event that names it, and SpiceDB is then written
// from what PostgreSQL records:
//
//   - Service creates, renames, and moves a directory or a file, and restricts
//     and unrestricts a directory, and changes a holder's grant on either,
//     built by New over its Dependencies: the database, a Tree, the Grants, a
//     Recorder, and an Applier. Options holds its level limit, and
//     MaxLevelLimit is the greatest one.
//   - Tree is the record of the tree the Service reads and writes.
//   - Grants is the log of changes to grants, package sharing's Service in a
//     running program.
//   - Applier is what brings an item's relationships to its record,
//     go-access/postgres's Applier in a running program.
//   - Recorder is the event recorder each change emits its event through.
//   - State is the state function that Applier reads the record with: the
//     parent and access_parent a directory must and must not have, and the
//     parent a file must have, or, for a change to a grant, the one role its
//     holder must have on the item.
//   - ErrRoot is the refusal to rename, move, restrict, or unrestrict the root.
//   - ErrAlreadyThere is the refusal to move an item to the directory it is in.
//   - ErrTooDeep is the refusal to create a directory below the level limit, or
//     to move one so that it or one beneath it would be there.
//   - ErrUncertain is a change whose commit failed, so PostgreSQL may hold it.
//   - ErrNotApplied is a change PostgreSQL holds and SpiceDB may not.
//
// A rename is the exception: it changes no relationship, so it commits to
// PostgreSQL alone, with no event.
//
// Each change takes versions from its caller, and is refused when what they
// guard has been moved, renamed, or marked for deletion since: the parent for a
// create, the directory for a restrict or an unrestrict, the item for a rename
// or a change to a grant, and the item and its new parent for a move.
//
// The event's data is go-access/postgres's Change as JSON, the item and
// the relationships the change ended, or the item and the holder whose grant
// changed, so a change can be applied again from
// its event alone, as the relay package does. The composition root builds the
// recorder over the outbox.
//
// A change stopped between its two stores leaves SpiceDB as it was: after a
// restrict, the readers above are still allowed; after an unrestrict, they are
// still refused; after a create, no one is allowed anything on the new item;
// after a move, access is still what the old place gave; and after a change to a
// grant, its holder still has what it had. The relay finishes it from its event.
// Running a restrict, an unrestrict, or a change to a grant again finishes it
// too, but a create's name is then taken, and a moved item is already there.
//
// See docs/ontology.md
package changes
