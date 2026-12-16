// Package changes runs the changes that span the tree in PostgreSQL and the
// relationships in SpiceDB, which share no transaction. Each commits to
// PostgreSQL first, with an event that names it, and SpiceDB is then written
// from what PostgreSQL records:
//
//   - Service creates, renames, moves, and deletes a directory or a file,
//     restricts and unrestricts a directory, and changes a holder's grant on
//     either. It creates, renames, and deletes a group, and adds and removes its
//     members, users and groups. New builds it over its Dependencies: a DB, a
//     Tree, the Groups, the Grants, a Recorder, and an Applier. Options holds its
//     level limit, and MaxLevelLimit is the greatest one.
//   - DB is the database, as a session that can begin transactions.
//   - Tree is the record of the tree the Service reads and writes.
//   - Groups is the record of which groups exist and which are inside which,
//     package groups' Service in a running program.
//   - Grants is the log of changes to grants and memberships, package sharing's
//     Service in a running program.
//   - Applier is what brings an item's relationships to its record, and clears
//     them once the item is gone, go-access/postgres's Applier in a running
//     program.
//   - Recorder is the event recorder each change emits its event through.
//   - State is the state function that Applier reads the record with: the
//     parent and access_parent a directory must and must not have, and the
//     parent a file must have, or, for a change to a grant, the one role its
//     holder must have on the item, and for a change to a membership, whether
//     the member must be in the group: as the Grants say for a user, and as the
//     Groups do for a group. An item being deleted must have nothing, and a
//     deleted group must be a holder of nothing.
//   - ErrRoot is the refusal to rename, move, delete, restrict, or unrestrict
//     the root.
//   - ErrAlreadyThere is the refusal to move an item to the directory it is in.
//   - ErrTooDeep is the refusal to create a directory below the level limit, or
//     to move one so that it or one beneath it would be there.
//   - ErrUncertain is a change whose commit failed, so PostgreSQL may hold it.
//   - ErrNotApplied is a change PostgreSQL holds and SpiceDB may not.
//   - ErrNotCleared is a deleted file whose relationships or row may remain.
//
// A rename and a group's creation are the exception: they change no
// relationship, so they commit to PostgreSQL alone, with no event.
//
// A file's delete has no event either. It commits the file as being deleted,
// which ends it for every caller and for State, then clears its relationships
// and removes its row. The sweeper package finds that row and finishes a delete
// that stopped in between.
//
// A directory's delete commits the directory and everything beneath it as being
// deleted, and ends there. The sweeper package does the rest.
//
// A group's delete has no event either. It commits the group's row and its
// nestings as gone, then clears what SpiceDB holds about the group. An apply that
// writes for a group as a holder keeps its row until the write is done, so the
// delete waits for it, and a later one finds the group gone. The sweeper package
// clears every deleted group again, from a record the Groups keep.
//
// Each change but a group's takes versions from its caller, and is refused when
// what they guard has been moved, renamed, or marked for deletion since: the
// parent for a create, the directory for a restrict or an unrestrict, the item
// for a rename, a delete, or a change to a grant, and the item and its new
// parent for a move. A group has no version: a group being granted to or
// gaining or losing a member must exist at the commit, as must a group being
// added to one, and may have another name by then.
//
// The event's data is go-access/postgres's Change as JSON, the item and the
// relationships the change ended, or the item and the holder whose grant
// changed, or the group and the member, so a change can be applied again from
// its event alone, as the relay package does. The composition root builds the
// recorder over the outbox.
//
// A change stopped between its two stores leaves SpiceDB as it was: after a
// restrict, the readers above are still allowed; after an unrestrict, they are
// still refused; after a create, no one is allowed anything on the new item;
// after a move, access is still what the old place gave; after a change to a
// grant, its holder still has what it had; and after a change to a membership,
// the member still has, or still lacks, what the group was granted. The relay
// finishes it from its event. After a group's delete its members still have what
// it was granted, until the sweeper finishes it. Running a restrict, an
// unrestrict, or a change to a grant or a membership again finishes it too, but
// a create's name is then taken, and a moved item is already there. Until a
// group's removal from another is applied, its old link and those added since
// can leave a group inside itself in SpiceDB, or a chain past groups.MaxChain.
//
// See docs/ontology.md
package changes
