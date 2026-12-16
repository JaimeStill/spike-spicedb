package groups

import (
	"errors"
	"fmt"
)

var (
	// ErrNotFound refuses a group that the record doesn't hold.
	ErrNotFound = errors.New("groups: not found")

	// ErrNameTaken refuses a name that another group has.
	ErrNameTaken = errors.New("groups: the name is taken")

	// ErrCycle refuses to put a group inside itself, directly or through others.
	ErrCycle = errors.New("groups: a group would be inside itself")

	// ErrChainTooLong refuses to nest a group where a chain would hold more than
	// [MaxChain] groups.
	ErrChainTooLong = errors.New("groups: a chain of nested groups would be too long")

	// ErrCursor refuses a cursor that the list of groups did not issue.
	ErrCursor = errors.New("groups: the cursor does not continue this list")
)

// NameError refuses a name that a group can't have.
type NameError struct {
	// Reason completes a sentence that the name begins, such as "must not be
	// empty".
	Reason string
}

func (e *NameError) Error() string {
	return fmt.Sprintf("groups: the name %s", e.Reason)
}
