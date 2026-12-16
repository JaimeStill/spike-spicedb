// Package items is what a caller does with the directories and files of the
// tree, each operation checked against the access authority first, and the
// HTTP routes over it:
//
//   - Service opens a directory or a file, lists a directory's page, what is
//     shared with the caller, and what the caller's search finds, creates,
//     renames, and moves a directory or a file, restricts and unrestricts a
//     directory, and lists, grants, and revokes access to either. New builds it over its
//     Dependencies: the tree's session, go-access's Authority, and packages
//     lists, changes, and sharing.
//   - Directory and File are the records opening and creating return.
//   - CreateDirectory and CreateFile are what creating takes, Rename what
//     renaming does, and Move what moving does. Grant and Revoke are what
//     those take, each with its Holder, a user or a group.
//   - Routes returns the HTTP routes, one group for each resource.
//   - ErrNotFound and ErrForbidden are the two refusals, and ErrUnanswered
//     reports a check that failed.
//   - InvalidError refuses a name, a type, the id of a directory to move
//     into, or the holder or the role of a grant.
//   - NotAppliedError is a change that is recorded and not yet applied, and
//     NotAppliedType is the type of the problem that answers it.
//
// An operation on one item reads its record, then asks the authority for that
// operation's own permission, fully consistent, so a revoke counts at once. A
// create is an operation on the directory it creates in, and a move is two: one
// on the item, and a create in its new directory. A refused caller gets
// ErrForbidden when it may open or manage the item, which it can then already
// see, and otherwise ErrNotFound, as for an item that doesn't exist. The lists
// take the authority's fastest answer, which may lag a write, except the list
// of who has access to an item, which is an operation on that item: every page
// of it checks share, and reads the grants fully consistent.
//
// A create, a restrict, and an unrestrict carry the version their directory's
// record had before the check, a grant and a revoke their item's, and a move its
// new directory's. Each is refused if that item has been moved, renamed, or
// marked for deletion since. A rename and a move take the item's own version
// from the caller, and are refused if the item isn't at it, but only after the
// check, so a wrong version reveals nothing to a caller who may not see the
// item.
//
// The package reaches the access engine only through go-access, and names no
// provider.
package items
