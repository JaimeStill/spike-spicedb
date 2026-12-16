package access

import "errors"

// Each sentinel names one read an [Authority] or an [Inspector], or one write
// or clearing a [Relationships], refuses before any provider call, except four:
// [ErrOverCap], which [Authority.Gather] returns once its pages pass its cap,
// [ErrInvalidToken], which a [RelationshipReader] also returns, and
// [ErrPreconditionFailed] and [ErrUnavailable], which a [Writer] returns. A refusal is its sentinel
// or wraps it with the detail, so errors.Is matches it.
var (
	// ErrNoEvaluations refuses an Evaluations call with no evaluations.
	ErrNoEvaluations = errors.New("access: no evaluations")

	// ErrLimit refuses a search whose limit is outside 1 to the provider's
	// Limits.MaxSearch, and a read of relationships whose limit is outside 1
	// to its Limits.MaxRelationships.
	ErrLimit = errors.New("access: limit out of range")

	// ErrTokenMismatch refuses a search continued under a different subject,
	// action, resource type, limit, or freshness than its first page used, and
	// a read of relationships continued under a different resource, relation,
	// or freshness.
	ErrTokenMismatch = errors.New("access: token from a different read")

	// ErrInvalidToken refuses a search continued with a token no [Authority]
	// issued, and a read of relationships continued with one no [Inspector]
	// issued or its provider no longer continues.
	ErrInvalidToken = errors.New("access: invalid token")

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

	// ErrIncompleteObject refuses the clearing of an object with no type or no
	// id, which an engine could take to mean any.
	ErrIncompleteObject = errors.New("access: incomplete object")

	// ErrUnavailable reports a write or a clearing that the engine failed to
	// answer, because it couldn't be reached, ran out of time, or had a failure
	// of its own. The next one would likely fail too, whatever it names. A
	// request the engine refused doesn't match it.
	ErrUnavailable = errors.New("access: the engine did not answer")
)
