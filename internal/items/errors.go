package items

import (
	"errors"
	"fmt"
)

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

// NotAppliedError reports a change to an item that PostgreSQL holds and the
// access authority may not, so the old access can last until the relay
// applies the change.
type NotAppliedError struct {
	// ID is the changed item's id.
	ID string

	// Err is the cause, which matches changes.ErrNotApplied.
	Err error
}

func (e *NotAppliedError) Error() string {
	return fmt.Sprintf("items: the change to %s is not yet applied: %v", e.ID, e.Err)
}

// Unwrap returns the cause.
func (e *NotAppliedError) Unwrap() error { return e.Err }
