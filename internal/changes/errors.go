package changes

import "errors"

// ErrRoot refuses to restrict or unrestrict the root directory, which has
// no directory above it to inherit from.
var ErrRoot = errors.New("changes: the root directory inherits from nothing")
