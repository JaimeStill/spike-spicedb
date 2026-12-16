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
	// item but may not do that to it, and an operation on groups to a caller who
	// may not administer them.
	ErrForbidden = errors.New("items: forbidden")

	// ErrUnanswered reports that the access authority failed to answer a
	// check, so the operation did nothing. The error wraps the cause too.
	ErrUnanswered = errors.New("items: the access authority did not answer")
)

// InvalidError refuses a command that gives an item or a group a value it can't
// have.
type InvalidError struct {
	// Field is the command's field, as JSON names it.
	Field string

	// Reason completes a sentence that Field begins, such as "must not be
	// empty".
	Reason string
}

func (e *InvalidError) Error() string {
	return fmt.Sprintf("items: the %s %s", e.Field, e.Reason)
}

// NotAppliedError reports a change to an item or a group that PostgreSQL holds
// and the access authority may not, so the old access can last until the relay
// applies the change, or the sweeper finishes a group's delete. An item just
// created had none, so no one can open it until then.
type NotAppliedError struct {
	// ID is the id of the changed or created item, or of the group that was
	// deleted or whose member was added or removed.
	ID string

	// Err is the cause, which matches changes.ErrNotApplied.
	Err error
}

func (e *NotAppliedError) Error() string {
	return fmt.Sprintf("items: the change to %s is not yet applied: %v", e.ID, e.Err)
}

// Unwrap returns the cause.
func (e *NotAppliedError) Unwrap() error { return e.Err }
