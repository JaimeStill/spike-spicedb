// Package sharing answers who has access to the items of the tree, from the
// grants in the access engine and the tree in PostgreSQL:
//
//   - Service lists the grants that give access to a directory or a file, built
//     by New over the tree's session and go-access's Inspector.
//   - Page asks for one page of an access list, by size and Cursor, and
//     AccessPage is the page returned.
//   - Grant is one grant: its holder, its Role, what it was made on, and
//     whether it lets its holder manage the item and not open it.
//   - RoleViewer, RoleEditor, and RoleOwner are the roles.
//   - ErrNotFound refuses an item the tree doesn't hold, ErrCursor a cursor the
//     list doesn't continue from, and ErrTreeChanged one issued before the
//     directories above the item changed. ErrUnanswered reports that the access
//     engine failed to answer.
//
// The list shows grants as they were given: a group is one holder, never its
// members. It decides nothing, and the package checks no caller's permission;
// package items does that before it asks. Nothing copies a grant into the
// database.
//
// An access list has no total: go-access counts no relationships, so an exact
// total would read every grant for each page.
//
// The package reaches the access engine only through go-access, and names no
// provider.
package sharing
