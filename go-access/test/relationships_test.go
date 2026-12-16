package access_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const (
	maxUpdates       = 4
	maxPreconditions = 2
)

type writer struct {
	writes  []access.Write
	cleared []access.Resource
	token   string
	err     error
}

func (w *writer) Write(_ context.Context, write access.Write) (string, error) {
	w.writes = append(w.writes, write)
	return w.token, w.err
}

func (w *writer) Clear(_ context.Context, object access.Resource) (string, error) {
	w.cleared = append(w.cleared, object)
	return w.token, w.err
}

func (w *writer) Limits() access.Limits {
	return access.Limits{MaxUpdates: maxUpdates, MaxPreconditions: maxPreconditions}
}

func relationship(user string) access.Relationship {
	return access.Relationship{
		Resource: access.Resource{Type: "document", ID: "plan"},
		Relation: "viewer",
		Subject:  access.Subject{Type: "user", ID: user},
	}
}

func touches(n int) []access.Update {
	updates := make([]access.Update, n)
	for i := range updates {
		updates[i] = access.Update{Operation: access.Touch, Relationship: relationship(fmt.Sprint("user", i))}
	}
	return updates
}

func preconditions(n int) []access.Precondition {
	conditions := make([]access.Precondition, n)
	for i := range conditions {
		conditions[i] = access.Precondition{Requirement: access.MustNotExist, Relationship: relationship(fmt.Sprint("other", i))}
	}
	return conditions
}

func TestWrite_RefusesNoUpdates(t *testing.T) {
	for _, updates := range [][]access.Update{nil, {}} {
		w := &writer{}
		_, err := access.NewRelationships(w).Write(t.Context(), access.Write{Updates: updates, Preconditions: preconditions(1)})
		if !errors.Is(err, access.ErrNoUpdates) {
			t.Errorf("updates %v: got %v, want ErrNoUpdates", updates, err)
		}
		if len(w.writes) != 0 {
			t.Errorf("updates %v: provider called %d times, want 0", updates, len(w.writes))
		}
	}
}

func TestWrite_RefusesARelationshipNamedTwice(t *testing.T) {
	cases := map[string]access.Operation{"two touches": access.Touch, "touch and delete": access.Delete}
	for name, second := range cases {
		t.Run(name, func(t *testing.T) {
			w := &writer{}
			updates := append(touches(2), access.Update{Operation: second, Relationship: relationship("user0")})
			_, err := access.NewRelationships(w).Write(t.Context(), access.Write{Updates: updates})
			if !errors.Is(err, access.ErrDuplicateRelationship) {
				t.Errorf("got %v, want ErrDuplicateRelationship", err)
			}
			if len(w.writes) != 0 {
				t.Errorf("provider called %d times, want 0", len(w.writes))
			}
		})
	}
}

func TestWrite_AcceptsTheSameObjectsUnderDistinctRelationships(t *testing.T) {
	base := relationship("ana")
	relation := base
	relation.Relation = "editor"
	subject := base
	subject.Subject.Relation = "member"
	w := &writer{}
	updates := []access.Update{
		{Operation: access.Touch, Relationship: base},
		{Operation: access.Touch, Relationship: relation},
		{Operation: access.Delete, Relationship: subject},
	}
	if _, err := access.NewRelationships(w).Write(t.Context(), access.Write{Updates: updates}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(w.writes) != 1 {
		t.Errorf("provider called %d times, want 1", len(w.writes))
	}
}

func TestWrite_RefusesOnePastTheMaxima(t *testing.T) {
	cases := map[string]struct {
		write access.Write
		want  error
	}{
		"updates":       {access.Write{Updates: touches(maxUpdates + 1)}, access.ErrTooManyUpdates},
		"preconditions": {access.Write{Updates: touches(1), Preconditions: preconditions(maxPreconditions + 1)}, access.ErrTooManyPreconditions},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := &writer{}
			_, err := access.NewRelationships(w).Write(t.Context(), c.write)
			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if len(w.writes) != 0 {
				t.Errorf("provider called %d times, want 0", len(w.writes))
			}
		})
	}
}

func TestWrite_PassesAWriteAtTheMaximaUnchanged(t *testing.T) {
	w := &writer{token: "zed"}
	updates := touches(maxUpdates)
	updates[1].Operation = access.Delete
	conditions := preconditions(maxPreconditions)
	conditions[0].Requirement = access.MustExist
	want := access.Write{Updates: slices.Clone(updates), Preconditions: slices.Clone(conditions)}
	token, err := access.NewRelationships(w).Write(t.Context(), access.Write{Updates: updates, Preconditions: conditions})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if token != "zed" {
		t.Errorf("token: got %q, want %q", token, "zed")
	}
	if len(w.writes) != 1 {
		t.Fatalf("provider called %d times, want 1", len(w.writes))
	}
	if got := w.writes[0]; !slices.Equal(got.Updates, want.Updates) || !slices.Equal(got.Preconditions, want.Preconditions) {
		t.Errorf("provider got %+v, want %+v", got, want)
	}
}

func TestWrite_WrapsAProviderError(t *testing.T) {
	failure := errors.New("engine down")
	_, err := access.NewRelationships(&writer{err: failure}).Write(t.Context(), access.Write{Updates: touches(1)})
	if !errors.Is(err, failure) {
		t.Fatalf("got %v, want it to wrap %v", err, failure)
	}
	if err == failure {
		t.Errorf("got the provider's error bare, want it wrapped")
	}
}

func TestClear_PassesTheObjectAndReturnsTheToken(t *testing.T) {
	w := &writer{token: "zed"}
	object := access.Resource{Type: "document", ID: "plan"}
	token, err := access.NewRelationships(w).Clear(t.Context(), object)
	if err != nil || token != "zed" {
		t.Errorf("Clear: got %q, %v, want %q", token, err, "zed")
	}
	if !slices.Equal(w.cleared, []access.Resource{object}) || len(w.writes) != 0 {
		t.Errorf("provider cleared %+v and wrote %+v, want %+v cleared alone", w.cleared, w.writes, object)
	}
}

func TestClear_RefusesAnIncompleteObject(t *testing.T) {
	for name, object := range map[string]access.Resource{
		"no type": {ID: "plan"},
		"no id":   {Type: "document"},
		"neither": {},
	} {
		t.Run(name, func(t *testing.T) {
			w := &writer{}
			_, err := access.NewRelationships(w).Clear(t.Context(), object)
			if !errors.Is(err, access.ErrIncompleteObject) {
				t.Errorf("got %v, want ErrIncompleteObject", err)
			}
			if len(w.cleared) != 0 {
				t.Errorf("provider called %d times, want 0", len(w.cleared))
			}
		})
	}
}

func TestClear_WrapsAProviderErrorAndWithholdsItsToken(t *testing.T) {
	failure := errors.New("engine down")
	token, err := access.NewRelationships(&writer{token: "zed", err: failure}).Clear(t.Context(), access.Resource{Type: "document", ID: "plan"})
	if !errors.Is(err, failure) || token != "" {
		t.Fatalf("got %q, %v, want no token and an error that wraps %v", token, err, failure)
	}
	if err == failure {
		t.Errorf("got the provider's error bare, want it wrapped")
	}
}

func TestRelationships_LimitsAreTheProvidersOwn(t *testing.T) {
	got := access.NewRelationships(&writer{}).Limits()
	if got != (access.Limits{MaxUpdates: maxUpdates, MaxPreconditions: maxPreconditions}) {
		t.Errorf("Limits: got %+v", got)
	}
}

func TestNewRelationships_PanicsOnANilWriter(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("NewRelationships(nil) did not panic")
		}
	}()
	access.NewRelationships(nil)
}
