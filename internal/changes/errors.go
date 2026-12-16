package changes

import "errors"

var (
	// ErrRoot refuses to rename, move, delete, restrict, or unrestrict the root
	// directory, which has no directory above it to be in or inherit from.
	ErrRoot = errors.New("changes: the root directory is in no other")

	// ErrAlreadyThere refuses to move an item to the directory it is in.
	ErrAlreadyThere = errors.New("changes: the item is already in that directory")

	// ErrTooDeep refuses to create a directory below the level limit, and to
	// move one that would be below it or would take one beneath it there.
	ErrTooDeep = errors.New("changes: a directory would be below the level limit")

	// ErrUncertain reports a change whose commit failed, so PostgreSQL may or
	// may not hold it. The error wraps the cause too. Running the change again
	// is always safe: a create that PostgreSQL holds is then refused, because
	// its name is taken, a rename or a move of an item, because the item's
	// version has advanced, and a delete, because the item or the group is gone.
	ErrUncertain = errors.New("changes: the commit failed, so the change may be recorded")

	// ErrNotApplied reports a change that PostgreSQL holds, with its event, and
	// that SpiceDB may not: its relationship write failed or never ran. The
	// error wraps the cause too. A relay over the event applies the change
	// later. A group's delete has no event, so the sweeper finishes it, and it
	// can't be run again, because the group is gone. Running a restrict, an
	// unrestrict, or a change to a grant or a membership again applies it
	// sooner; a create or a move can't be run again, because the name is taken
	// or the item is already there.
	ErrNotApplied = errors.New("changes: recorded, not yet applied")

	// ErrNotCleared reports a file that is deleted and whose relationships or
	// row may remain: the cleanup after the commit failed or never ran. The
	// error wraps the cause too. The file is gone to every caller, and its name
	// stays taken until the sweeper finishes the cleanup.
	ErrNotCleared = errors.New("changes: deleted, not yet cleared")
)
