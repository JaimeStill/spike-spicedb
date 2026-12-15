// Package items is what a caller does with the directories and files of the
// tree, each operation checked against the access authority first, and the
// HTTP routes over it:
//
//   - Service opens a directory or a file, and lists a directory's page,
//     what is shared with the caller, and what the caller's search finds,
//     built by New over the tree's session, go-access's Authority, and
//     package lists.
//   - Directory and File are the records opening returns.
//   - Routes returns the HTTP routes, one group for each resource.
//   - ErrNotFound and ErrForbidden are the two refusals, and ErrUnanswered
//     reports a check that failed.
//
// An operation on one item reads its record, then asks the authority for that
// operation's own permission, fully consistent, so a revoke counts at once. A
// refused caller gets ErrForbidden when it may open or manage the item, which
// it can then already see, and otherwise ErrNotFound, as for an item that
// doesn't exist. The lists take the authority's fastest answer, which may lag
// a write.
//
// The package reaches the access engine only through go-access, and names no
// provider.
package items
