package changes

import "errors"

var (
	// ErrRoot refuses to restrict or unrestrict the root directory, which has
	// no directory above it to inherit from.
	ErrRoot = errors.New("changes: the root directory inherits from nothing")

	// ErrNotApplied reports a change that PostgreSQL holds, with its event, and
	// that SpiceDB may not: its relationship write failed or never ran. The
	// error wraps the cause too. Running the change again is always safe.
	ErrNotApplied = errors.New("changes: recorded, not yet applied")
)
