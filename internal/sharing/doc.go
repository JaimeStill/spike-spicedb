// Package sharing answers who has access to the items of the tree, from the
// grants in the access engine and the tree in PostgreSQL, and who is in a
// group, from the engine alone. It keeps the access log, PostgreSQL's record of
// each change the service made to a grant or a membership:
//
//   - Service lists the grants that give access to a directory or a file, and a
//     group's members, adds to the access log, says what the log requires of a
//     holder's grant or membership, and keeps the root's last owner, built by
//     New over the tree's session and go-access's Inspector.
//   - Page asks for one page of an access list, by size and Cursor, and
//     AccessPage is the page returned.
//   - Grant is one grant: its holder, its Role, what it was made on, and
//     whether it lets its holder manage the item and not open it.
//   - MemberPage asks for one page of a group's members, by size and
//     MemberCursor, and MemberList is the page returned.
//   - RoleViewer, RoleEditor, and RoleOwner are the roles, RoleMember is the
//     one on a group, and NoRole stands for none in an Entry.
//   - Entry is one change to a grant or a membership, as the log records it.
//     User and Group name its holder, GroupResource the group a member is in,
//     and ValidHolderID says which ids a holder can have.
//   - ErrLastOwner refuses to leave the root with no user as its owner.
//   - ErrNotFound refuses an item the tree doesn't hold, ErrCursor a cursor the
//     list doesn't continue from, and ErrTreeChanged one issued before the
//     directories above the item changed. ErrUnanswered reports that the access
//     engine failed to answer.
//
// The list shows grants as they were given: a group is one holder, never its
// members. It decides nothing, and the package checks no caller's permission;
// package items does that before it asks.
//
// # The access log
//
// The log is only ever added to, and its newest entry for a holder on an item
// is what the access engine must hold between the two. For a membership, the
// item is the group and the holder its member. A group's membership of another
// is logged too, but package groups' record of it is what the engine must hold.
// A grant or a membership with no entry, such as an imported one, stays as it
// is. No access decision and no list reads the log. Two things do: Required, to
// apply a change, and KeepOwner, which can refuse a change on the root and
// never allows anyone anything.
//
// Package changes calls Record, Required, LockOwners, and KeepOwner, and commits
// each entry with its event. The tree package's migrations create the table.
//
// # Paging
//
// Neither list has a total: go-access counts no relationships, so an exact
// total would read every grant, or every member, for each page.
//
// The package reaches the access engine only through go-access, and names no
// provider.
package sharing
