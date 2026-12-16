package tree

import "errors"

var (
	// ErrStale refuses to hold a directory or a file that was moved, renamed,
	// or marked for deletion after the caller read its version.
	ErrStale = errors.New("tree: the item has changed since its version was read")

	// ErrVersionMismatch refuses to move, rename, or delete an item that is not
	// at the version given for it.
	ErrVersionMismatch = errors.New("tree: the item is not at the version given")
)
