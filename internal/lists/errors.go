package lists

import "errors"

var (
	// ErrNotFound refuses a list the caller may not see, as if what it
	// lists did not exist.
	ErrNotFound = errors.New("lists: not found")
	// ErrUnanswered reports that the access authority failed to answer, which
	// is neither a refusal nor an empty list. The error wraps the cause too.
	ErrUnanswered = errors.New("lists: the access authority did not answer")
	// ErrCursor refuses a cursor that this list of this query did not
	// issue.
	ErrCursor = errors.New("lists: the cursor does not continue this list")
	// ErrPageSize refuses a page size below 0 or above MaxPageSize.
	ErrPageSize = errors.New("lists: the page size is outside 0 to MaxPageSize")
	// ErrTooManyGrants refuses to list what is shared with, or search for, a
	// caller who holds more grants, or owns more directories, than
	// ListOptions.MaxGrants, rather than list some.
	ErrTooManyGrants = errors.New("lists: the caller holds more grants than MaxGrants")
)
