package access

import (
	"context"
	"fmt"
)

// RelationshipReader is the interface a provider implements to read a
// resource's own relationships, apart from [Reader] so a consumer of
// decisions never holds it. Callers reach it through an [Inspector], which
// refuses a malformed read before the RelationshipReader sees it.
type RelationshipReader interface {
	// ReadRelationships returns one page of the inspection, as
	// [Inspector.Relationships] describes it. The inspection's Token, when not
	// empty, is one the provider returned, perhaps under another Limit; the
	// page's Token is the provider's own, empty after the last page. A Token
	// the engine no longer continues is an error matching [ErrInvalidToken].
	ReadRelationships(ctx context.Context, freshness Freshness, inspection Inspection) (RelationshipPage, error)

	// Limits states the provider's bounds.
	Limits() Limits
}

// Inspector is the front that administers access: it reads the relationships
// themselves, for a program that shows who was granted what. It decides
// nothing, so a caller's own access is asked of an [Authority] first. It
// refuses a malformed read before any call to its [RelationshipReader], and
// issues its own tokens, each binding the provider's token to the read that
// produced it. An Inspector is safe for concurrent use when its
// RelationshipReader is.
type Inspector struct {
	reader RelationshipReader
	limits Limits
}

// NewInspector fronts reader, reading its Limits once. It panics on a nil
// reader.
func NewInspector(reader RelationshipReader) *Inspector {
	if reader == nil {
		panic("access: NewInspector requires a RelationshipReader")
	}
	return &Inspector{reader: reader, limits: reader.Limits()}
}

// Limits returns the provider's bounds as NewInspector read them.
func (i *Inspector) Limits() Limits {
	return i.limits
}

// Relationships returns one page of the relationships written on
// inspection.Resource itself: none that it inherits, and a group as the group
// it is, never as its members. A resource with none is an empty page.
//
// A Limit outside 1 to Limits.MaxRelationships is refused with [ErrLimit]. An
// empty Token asks for the first page. A page's Token continues the read, at
// the same limit or another, and is refused with [ErrTokenMismatch] under a
// different resource, relation, or freshness than the first page used, or with
// [ErrInvalidToken] when no Inspector issued it or the provider no longer
// continues it. A page's empty Token ends the read; a page that fills its
// limit can have a Token when nothing follows.
//
// The first page is as fresh as freshness asks. A later page is at least as
// fresh as the first, and can miss what was written after it: a read that must
// reflect a later write starts again. The pages together hold each
// relationship that stays in place throughout the read exactly once.
func (i *Inspector) Relationships(ctx context.Context, freshness Freshness, inspection Inspection) (RelationshipPage, error) {
	if err := checkLimit(inspection.Limit, i.limits.MaxRelationships); err != nil {
		return RelationshipPage{}, err
	}
	mark := fingerprint(freshness, "relationships", inspection.Resource.Type, inspection.Resource.ID, inspection.Relation)
	if inspection.Token != "" {
		provider, err := unwrap(inspection.Token, mark)
		if err != nil {
			return RelationshipPage{}, err
		}
		inspection.Token = provider
	}
	page, err := i.reader.ReadRelationships(ctx, freshness, inspection)
	if err != nil {
		return RelationshipPage{}, fmt.Errorf("access: relationships: %w", err)
	}
	if page.Token != "" {
		page.Token = wrap(page.Token, mark)
	}
	return page, nil
}
