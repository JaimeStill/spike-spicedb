package access_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const maxRelationships = 50

type inspectionCall struct {
	freshness  access.Freshness
	inspection access.Inspection
}

type relationshipReader struct {
	calls []inspectionCall
	next  string
	err   error
}

var held = []access.Relationship{{
	Resource: access.Resource{Type: "document", ID: "plan"},
	Relation: "viewer",
	Subject:  access.Subject{Type: "group", ID: "eng", Relation: "member"},
}}

func (r *relationshipReader) ReadRelationships(_ context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	r.calls = append(r.calls, inspectionCall{freshness, inspection})
	if r.err != nil {
		return access.RelationshipPage{}, r.err
	}
	return access.RelationshipPage{Relationships: held, Token: r.next}, nil
}

func (r *relationshipReader) Limits() access.Limits {
	return access.Limits{MaxSearch: 1, MaxRelationships: maxRelationships}
}

func inspection() access.Inspection {
	return access.Inspection{Resource: access.Resource{Type: "document", ID: "plan"}, Relation: "viewer", Limit: 10}
}

func TestRelationships_ReturnsThePage(t *testing.T) {
	r := &relationshipReader{}
	page, err := access.NewInspector(r).Relationships(t.Context(), access.Consistent(), inspection())
	if err != nil {
		t.Fatal(err)
	}
	if want := (access.RelationshipPage{Relationships: held}); !reflect.DeepEqual(page, want) {
		t.Errorf("got %+v, want %+v", page, want)
	}
	if want := []inspectionCall{{access.Consistent(), inspection()}}; !reflect.DeepEqual(r.calls, want) {
		t.Errorf("provider got %+v, want %+v", r.calls, want)
	}
}

func TestRelationships_KeepsToTheLimitBounds(t *testing.T) {
	for limit, accepted := range map[int]bool{-1: false, 0: false, 1: true, maxRelationships: true, maxRelationships + 1: false} {
		r := &relationshipReader{}
		i := inspection()
		i.Limit = limit
		_, err := access.NewInspector(r).Relationships(t.Context(), access.Freshness{}, i)
		if accepted && err != nil || !accepted && !errors.Is(err, access.ErrLimit) {
			t.Errorf("limit %d: got %v, want accepted %v", limit, err, accepted)
		}
		if called := len(r.calls) > 0; called != accepted {
			t.Errorf("limit %d: provider called %v, want %v", limit, called, accepted)
		}
	}
}

func TestRelationships_ContinuesTheSameReadAlone(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*access.Inspection, *access.Freshness)
		want   error
	}{
		"unchanged":        {func(*access.Inspection, *access.Freshness) {}, nil},
		"limit":            {func(i *access.Inspection, _ *access.Freshness) { i.Limit = 11 }, nil},
		"resource type":    {func(i *access.Inspection, _ *access.Freshness) { i.Resource.Type = "folder" }, access.ErrTokenMismatch},
		"resource id":      {func(i *access.Inspection, _ *access.Freshness) { i.Resource.ID = "memo" }, access.ErrTokenMismatch},
		"relation":         {func(i *access.Inspection, _ *access.Freshness) { i.Relation = "" }, access.ErrTokenMismatch},
		"freshness choice": {func(_ *access.Inspection, f *access.Freshness) { *f = access.Consistent() }, access.ErrTokenMismatch},
		"freshness token":  {func(_ *access.Inspection, f *access.Freshness) { *f = access.AtLeast("other") }, access.ErrTokenMismatch},
		"a token of its own": {func(i *access.Inspection, _ *access.Freshness) {
			i.Token = "provider-cursor"
		}, access.ErrInvalidToken},
	} {
		t.Run(name, func(t *testing.T) {
			r := &relationshipReader{next: "provider-cursor"}
			i, freshness, next := access.NewInspector(r), access.AtLeast("zed"), inspection()
			first, err := i.Relationships(t.Context(), freshness, next)
			if err != nil {
				t.Fatal(err)
			}
			if first.Token == "" || first.Token == r.next {
				t.Fatalf("got token %q, want the Inspector's own", first.Token)
			}
			next.Token = first.Token
			c.change(&next, &freshness)
			if _, err := i.Relationships(t.Context(), freshness, next); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if c.want != nil {
				if len(r.calls) != 1 {
					t.Errorf("provider called %d times, want 1", len(r.calls))
				}
				return
			}
			if got := r.calls[1].inspection.Token; got != r.next {
				t.Errorf("provider got token %q, want its own", got)
			}
		})
	}
}

func TestRelationships_WrapsAProviderError(t *testing.T) {
	_, err := access.NewInspector(&relationshipReader{err: access.ErrInvalidToken}).Relationships(t.Context(), access.Freshness{}, inspection())
	if !errors.Is(err, access.ErrInvalidToken) || err == access.ErrInvalidToken {
		t.Errorf("got %v, want it to wrap the provider's ErrInvalidToken", err)
	}
}

func TestNewInspector_PanicsOnANilReader(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("NewInspector(nil) did not panic")
		}
	}()
	access.NewInspector(nil)
}
