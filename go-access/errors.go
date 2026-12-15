package access

import "errors"

// Each sentinel names one read an [Authority], or one write a
// [Relationships], refuses before any provider call, except two:
// [ErrOverCap], which [Authority.Gather] returns once its pages pass its cap,
// and [ErrPreconditionFailed], which a [Writer] returns. A refusal is its
// sentinel or wraps it with the detail, so errors.Is matches it.
var (
	// ErrNoEvaluations refuses an Evaluations call with no evaluations.
	ErrNoEvaluations = errors.New("access: no evaluations")

	// ErrLimit refuses a search whose limit is outside 1 to the provider's
	// Limits.MaxSearch.
	ErrLimit = errors.New("access: search limit out of range")

	// ErrTokenMismatch refuses a search continued under a different subject,
	// action, resource type, limit, or freshness than its first page used.
	ErrTokenMismatch = errors.New("access: search token from a different search")

	// ErrInvalidToken refuses a search continued with a token no
	// [Authority] issued.
	ErrInvalidToken = errors.New("access: invalid search token")

	// ErrOverCap refuses a gather whose search finds more distinct ids than
	// its cap.
	ErrOverCap = errors.New("access: gather found more ids than its cap")

	// ErrNoUpdates refuses a write with no updates.
	ErrNoUpdates = errors.New("access: no updates")

	// ErrDuplicateRelationship refuses a write that names one relationship
	// in more than one update, whatever their operations.
	ErrDuplicateRelationship = errors.New("access: relationship named twice")

	// ErrTooManyUpdates refuses a write with more updates than the
	// provider's Limits.MaxUpdates.
	ErrTooManyUpdates = errors.New("access: too many updates")

	// ErrTooManyPreconditions refuses a write with more preconditions than
	// the provider's Limits.MaxPreconditions.
	ErrTooManyPreconditions = errors.New("access: too many preconditions")

	// ErrPreconditionFailed refuses a write one of whose preconditions does
	// not hold; nothing of the write applied. No other failure matches it.
	ErrPreconditionFailed = errors.New("access: precondition failed")
)
