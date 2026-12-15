package access

import (
	"context"
	"fmt"
)

// Relationships is the front callers write through. It refuses a malformed
// write before any call to its [Writer], and never splits one. A
// Relationships is safe for concurrent use when its Writer is.
type Relationships struct {
	writer Writer
	limits Limits
}

// NewRelationships fronts writer, reading its Limits once. It panics on a
// nil writer.
func NewRelationships(writer Writer) *Relationships {
	if writer == nil {
		panic("access: NewRelationships requires a Writer")
	}
	return &Relationships{writer: writer, limits: writer.Limits()}
}

// Limits returns the provider's bounds as NewRelationships read them.
func (r *Relationships) Limits() Limits {
	return r.limits
}

// Write applies the write atomically and returns the provider's token for
// it, which [AtLeast] takes. A write with no updates is refused with
// [ErrNoUpdates]; more than Limits.MaxUpdates updates with
// [ErrTooManyUpdates]; more than Limits.MaxPreconditions preconditions with
// [ErrTooManyPreconditions]; and a relationship named by more than one
// update, whatever their operations, with [ErrDuplicateRelationship]. A
// write whose precondition does not hold applies nothing and is refused with
// [ErrPreconditionFailed].
func (r *Relationships) Write(ctx context.Context, write Write) (string, error) {
	if len(write.Updates) == 0 {
		return "", ErrNoUpdates
	}
	if len(write.Updates) > r.limits.MaxUpdates {
		return "", fmt.Errorf("%w: %d past %d", ErrTooManyUpdates, len(write.Updates), r.limits.MaxUpdates)
	}
	if len(write.Preconditions) > r.limits.MaxPreconditions {
		return "", fmt.Errorf("%w: %d past %d", ErrTooManyPreconditions, len(write.Preconditions), r.limits.MaxPreconditions)
	}
	named := make(map[Relationship]struct{}, len(write.Updates))
	for _, u := range write.Updates {
		if _, ok := named[u.Relationship]; ok {
			return "", fmt.Errorf("%w: %+v", ErrDuplicateRelationship, u.Relationship)
		}
		named[u.Relationship] = struct{}{}
	}
	token, err := r.writer.Write(ctx, write)
	if err != nil {
		return "", fmt.Errorf("access: write: %w", err)
	}
	return token, nil
}
