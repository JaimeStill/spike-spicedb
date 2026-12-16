package spicedb_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

var plan = access.Resource{Type: "document", ID: "plan"}

func holding(count int) (held []*v1.ReadRelationshipsResponse, want []access.Relationship) {
	for i := range count {
		id := fmt.Sprint("eng-", i)
		held = append(held, &v1.ReadRelationshipsResponse{
			Relationship: &v1.Relationship{
				Resource: &v1.ObjectReference{ObjectType: "document", ObjectId: "plan"},
				Relation: "viewer",
				Subject:  &v1.SubjectReference{Object: &v1.ObjectReference{ObjectType: "group", ObjectId: id}, OptionalRelation: "member"},
			},
			AfterResultCursor: &v1.Cursor{Token: "after-" + id},
		})
		want = append(want, access.Relationship{
			Resource: plan,
			Relation: "viewer",
			Subject:  access.Subject{Type: "group", ID: id, Relation: "member"},
		})
	}
	return held, want
}

func TestReadRelationships_PagesUnderOneEngineLimit(t *testing.T) {
	const most = 1_000
	for name, c := range map[string]struct {
		held   int
		limits []int
		pages  []int
	}{
		"none":                         {0, []int{2}, []int{0}},
		"a page not filled":            {1, []int{2}, []int{1}},
		"a page just filled":           {2, []int{2}, []int{2}},
		"the limit changes":            {6, []int{2, 3, 1}, []int{2, 3, 1}},
		"the engine's limit is filled": {most, []int{most, 1}, []int{most, 0}},
		"one past the engine's limit":  {most + 1, []int{most, 1}, []int{most, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			held, want := holding(c.held)
			s := &standIn{held: held}
			i := access.NewInspector(serve(t, s))
			inspection := access.Inspection{Resource: plan, Relation: "viewer"}
			var got []access.Relationship
			var cursor *v1.Cursor
			for n, limit := range c.limits {
				inspection.Limit = limit
				page, err := i.Relationships(t.Context(), access.Consistent(), inspection)
				if err != nil {
					t.Fatalf("page %d: %v", n, err)
				}
				if len(page.Relationships) != c.pages[n] {
					t.Errorf("page %d: got %d relationships, want %d", n, len(page.Relationships), c.pages[n])
				}
				if last := n == len(c.limits)-1; last != (page.Token == "") {
					t.Errorf("page %d of %d: got token %q", n, len(c.limits), page.Token)
				}
				asked := &v1.ReadRelationshipsRequest{
					Consistency:        fullyConsistent,
					RelationshipFilter: &v1.RelationshipFilter{ResourceType: "document", OptionalResourceId: "plan", OptionalRelation: "viewer"},
					OptionalLimit:      most,
					OptionalCursor:     cursor,
				}
				if !s.reads[n].EqualVT(asked) {
					t.Errorf("page %d: SpiceDB got %v, want %v", n, s.reads[n], asked)
				}
				got = append(got, page.Relationships...)
				if len(got) > 0 {
					cursor = &v1.Cursor{Token: "after-" + got[len(got)-1].Subject.ID}
				}
				inspection.Token = page.Token
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %d relationships, want the %d held, in SpiceDB's order", len(got), len(want))
			}
		})
	}
}

func TestReadRelationships_SendsEachFreshness(t *testing.T) {
	for name, c := range map[string]struct {
		freshness access.Freshness
		want      *v1.Consistency
	}{
		"fastest":           {access.Freshness{}, minimizeLatency},
		"at least as fresh": {access.AtLeast("written"), atLeastAsFresh("written")},
		"fully consistent":  {access.Consistent(), fullyConsistent},
	} {
		t.Run(name, func(t *testing.T) {
			s := &standIn{}
			if _, err := access.NewInspector(serve(t, s)).Relationships(t.Context(), c.freshness, access.Inspection{Resource: plan, Limit: 1}); err != nil {
				t.Fatal(err)
			}
			if !s.reads[0].Consistency.EqualVT(c.want) {
				t.Errorf("got consistency %v, want %v", s.reads[0].Consistency, c.want)
			}
		})
	}
}

func TestReadRelationships_RefusesBeforeAnyCall(t *testing.T) {
	for name, c := range map[string]struct {
		freshness access.Freshness
		resource  access.Resource
	}{
		"no type":                {access.Consistent(), access.Resource{ID: "plan"}},
		"no id":                  {access.Consistent(), access.Resource{Type: "document"}},
		"an unknown consistency": {access.Freshness{Consistency: access.FullyConsistent + 1}, plan},
	} {
		t.Run(name, func(t *testing.T) {
			s := &standIn{}
			if _, err := access.NewInspector(serve(t, s)).Relationships(t.Context(), c.freshness, access.Inspection{Resource: c.resource, Limit: 1}); err == nil {
				t.Error("got no error")
			}
			if len(s.keys) != 0 {
				t.Errorf("SpiceDB called %d times, want 0", len(s.keys))
			}
		})
	}
}

func TestReadRelationships_NamesOnlyARefusedCursor(t *testing.T) {
	for name, c := range map[string]struct {
		err     error
		refused bool
	}{
		"the cursor is invalid":      {refusal(t, codes.InvalidArgument, v1.ErrorReason_ERROR_REASON_INVALID_CURSOR), true},
		"its revision is too old":    {status.Error(codes.OutOfRange, "invalid revision"), true},
		"SpiceDB refuses the filter": {refusal(t, codes.FailedPrecondition, v1.ErrorReason_ERROR_REASON_UNKNOWN_RELATION_OR_PERMISSION), false},
		"SpiceDB is unreachable":     {status.Error(codes.Unavailable, "down"), false},
	} {
		t.Run(name, func(t *testing.T) {
			held, _ := holding(2)
			s := &standIn{held: held}
			i := access.NewInspector(serve(t, s))
			first, err := i.Relationships(t.Context(), access.Consistent(), access.Inspection{Resource: plan, Limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			s.err = c.err
			_, err = i.Relationships(t.Context(), access.Consistent(), access.Inspection{Resource: plan, Limit: 1, Token: first.Token})
			if errors.Is(err, access.ErrInvalidToken) != c.refused || status.Code(err) != status.Code(c.err) {
				t.Errorf("got %v, want ErrInvalidToken %v and code %v", err, c.refused, status.Code(c.err))
			}
		})
	}
}

func TestReadRelationships_FailsWithoutACursor(t *testing.T) {
	held, _ := holding(1)
	held[0].AfterResultCursor = nil
	if _, err := access.NewInspector(serve(t, &standIn{held: held})).Relationships(t.Context(), access.Consistent(), access.Inspection{Resource: plan, Limit: 1}); err == nil {
		t.Error("got no error for a relationship a read can't continue after")
	}
}
