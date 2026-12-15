package tree

import "errors"

// ErrStale refuses to hold a directory that was moved, renamed, or marked for
// deletion after the caller read its version.
var ErrStale = errors.New("tree: the directory has changed since its version was read")
