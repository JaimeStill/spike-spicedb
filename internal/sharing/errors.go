package sharing

import "errors"

var (
	// ErrNotFound refuses an item that the tree doesn't hold.
	ErrNotFound = errors.New("sharing: not found")

	// ErrUnanswered reports that the access engine failed to answer, which is
	// not an empty list. The error wraps the cause too.
	ErrUnanswered = errors.New("sharing: the access engine did not answer")

	// ErrLastOwner refuses to revoke or lower the root's last owner who is a
	// user, in a grant of its own.
	ErrLastOwner = errors.New("sharing: the root would have no user as its owner")

	// ErrCursor refuses a cursor that this item's access list, or this group's
	// list of members, did not issue, or that the access engine no longer
	// continues.
	ErrCursor = errors.New("sharing: the cursor does not continue this list")

	// ErrTreeChanged refuses a cursor once the item, or a directory above it,
	// has been moved, restricted, or unrestricted since the page that issued
	// it, because the list is then another one.
	ErrTreeChanged = errors.New("sharing: the item, or a directory above it, has changed since the page before")
)
