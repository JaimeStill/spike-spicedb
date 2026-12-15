package lists

import "errors"

var (
	// ErrNotFound refuses a list the caller may not see, as if what it
	// lists did not exist.
	ErrNotFound = errors.New("lists: not found")
	// ErrCursor refuses a cursor that this list of this query did not
	// issue.
	ErrCursor = errors.New("lists: the cursor does not continue this list")
	// ErrPageSize refuses a page size below 0 or above MaxPageSize.
	ErrPageSize = errors.New("lists: the page size is outside 0 to MaxPageSize")
)
