package items

import "errors"

var (
	// ErrNotFound refuses an item that is missing, pending, or being deleted,
	// and one the caller may neither open nor manage, so a caller can't tell
	// them apart.
	ErrNotFound = errors.New("items: not found")

	// ErrForbidden refuses an operation to a caller who may open or manage the
	// item but may not do that to it.
	ErrForbidden = errors.New("items: forbidden")

	// ErrUnanswered reports that the access authority failed to answer a
	// check, so the operation did nothing. The error wraps the cause too.
	ErrUnanswered = errors.New("items: the access authority did not answer")
)
