package changes

import "errors"

var (
	// ErrRoot refuses to restrict or unrestrict the root directory, which has
	// no directory above it to inherit from.
	ErrRoot = errors.New("changes: the root directory inherits from nothing")

	// ErrTooDeep refuses to create a directory below the level limit.
	ErrTooDeep = errors.New("changes: the directory would be below the level limit")

	// ErrUncertain reports a change whose commit failed, so PostgreSQL may or
	// may not hold it. The error wraps the cause too. Running the change again
	// is always safe: a create that PostgreSQL holds is then refused, because
	// its name is taken.
	ErrUncertain = errors.New("changes: the commit failed, so the change may be recorded")

	// ErrNotApplied reports a change that PostgreSQL holds, with its event, and
	// that SpiceDB may not: its relationship write failed or never ran. The
	// error wraps the cause too. A relay over the event applies the change
	// later. Running a restrict or an unrestrict again applies it sooner; a
	// create can't be run again, because its name is taken.
	ErrNotApplied = errors.New("changes: recorded, not yet applied")
)
