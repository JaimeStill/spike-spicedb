// Package items is what a caller does with the directories and files of the
// tree, each operation checked against the access authority first, and the
// HTTP routes over it:
//
//   - Service opens a directory or a file, lists a directory's page, what is
//     shared with the caller, and what the caller's search finds, creates a
//     directory or a file, and restricts and unrestricts a directory. New
//     builds it over the tree's session, go-access's Authority, and packages
//     lists and changes.
//   - Directory and File are the records opening and creating return.
//   - CreateDirectory and CreateFile are what creating takes.
//   - Routes returns the HTTP routes, one group for each resource.
//   - ErrNotFound and ErrForbidden are the two refusals, and ErrUnanswered
//     reports a check that failed.
//   - InvalidError refuses a create's name or type.
//   - NotAppliedError is a change that is recorded and not yet applied, and
//     NotAppliedType is the type of the problem that answers it.
//
// An operation on one item reads its record, then asks the authority for that
// operation's own permission, fully consistent, so a revoke counts at once. A
// create is an operation on the directory it creates in. A refused caller gets
// ErrForbidden when it may open or manage the item, which it can then already
// see, and otherwise ErrNotFound, as for an item that doesn't exist. The lists
// take the authority's fastest answer, which may lag a write.
//
// A change carries the version its directory's record had before the check, and
// is refused if that directory has been moved, renamed, or marked for deletion
// since.
//
// The package reaches the access engine only through go-access, and names no
// provider.
package items
