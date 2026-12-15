package changes_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
)

const (
	parentID = "01a275db-9cde-7661-b15d-b6ccfb021ce9"
	childID  = "01a275db-9cfb-7288-862b-2ce676c4a720"
)

type journal struct {
	steps   []string
	failing string
}

func (j *journal) step(name string) error {
	j.steps = append(j.steps, name)
	if name == j.failing {
		return errors.New(name + " failed")
	}
	return nil
}

type tree struct{ *journal }

func (t tree) Directory(_ context.Context, id string) (blobfs.Directory, error) {
	switch id {
	case blobfs.RootID:
		return blobfs.Directory{ID: id, Name: "/"}, nil
	case childID:
		parent := parentID
		return blobfs.Directory{ID: id, ParentID: &parent, Name: "child"}, nil
	}
	return blobfs.Directory{}, blobfs.ErrNotFound
}

func (t tree) Restrict(context.Context, string) error { return t.step("record the restriction") }

func (t tree) Unrestrict(context.Context, string) error { return t.step("remove the restriction") }

type writer struct {
	*journal
	writes []access.Write
}

func (w *writer) Write(_ context.Context, write access.Write) (string, error) {
	w.writes = append(w.writes, write)
	if write.Updates[0].Operation == access.Delete {
		return "deleted", w.step("delete access_parent")
	}
	return "touched", w.step("touch access_parent")
}

func (*writer) Limits() access.Limits { return access.Limits{MaxUpdates: 10, MaxPreconditions: 10} }

func newService(failing string) (*changes.Service, *journal, *writer) {
	j := &journal{failing: failing}
	w := &writer{journal: j}
	return changes.New(tree{j}, access.NewRelationships(w)), j, w
}

func TestRestrictRemovesTheLinkBeforeRecording(t *testing.T) {
	s, j, w := newService("")
	token, err := s.Restrict(t.Context(), childID)
	if err != nil {
		t.Fatalf("Restrict: %v", err)
	}
	if want := []string{"delete access_parent", "record the restriction"}; !slices.Equal(j.steps, want) {
		t.Errorf("steps %q, want %q", j.steps, want)
	}
	if token != "deleted" {
		t.Errorf("token %q, want the delete's", token)
	}
	assertLink(t, w.writes, access.Delete)
}

func TestUnrestrictRemovesTheRecordBeforeLinking(t *testing.T) {
	s, j, w := newService("")
	token, err := s.Unrestrict(t.Context(), childID)
	if err != nil {
		t.Fatalf("Unrestrict: %v", err)
	}
	if want := []string{"remove the restriction", "touch access_parent"}; !slices.Equal(j.steps, want) {
		t.Errorf("steps %q, want %q", j.steps, want)
	}
	if token != "touched" {
		t.Errorf("token %q, want the touch's", token)
	}
	assertLink(t, w.writes, access.Touch)
}

func assertLink(t *testing.T, writes []access.Write, operation access.Operation) {
	t.Helper()
	want := []access.Write{{Updates: []access.Update{{
		Operation: operation,
		Relationship: access.Relationship{
			Resource: access.Resource{Type: "directory", ID: childID},
			Relation: "access_parent",
			Subject:  access.Subject{Type: "directory", ID: parentID},
		},
	}}}}
	if !reflect.DeepEqual(writes, want) {
		t.Errorf("wrote %+v, want %+v", writes, want)
	}
}

func TestAChangeStoppedAtItsFirstStepTakesNoSecond(t *testing.T) {
	for _, c := range []struct {
		name    string
		failing string
		run     func(*changes.Service, context.Context, string) (string, error)
	}{
		{"restrict", "delete access_parent", (*changes.Service).Restrict},
		{"unrestrict", "remove the restriction", (*changes.Service).Unrestrict},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, j, _ := newService(c.failing)
			if _, err := c.run(s, t.Context(), childID); err == nil {
				t.Fatal("no error")
			}
			if want := []string{c.failing}; !slices.Equal(j.steps, want) {
				t.Errorf("steps %q, want %q", j.steps, want)
			}
		})
	}
}

func TestTheRootIsRefused(t *testing.T) {
	for name, run := range map[string]func(*changes.Service, context.Context, string) (string, error){
		"restrict":   (*changes.Service).Restrict,
		"unrestrict": (*changes.Service).Unrestrict,
	} {
		t.Run(name, func(t *testing.T) {
			s, j, _ := newService("")
			if _, err := run(s, t.Context(), blobfs.RootID); !errors.Is(err, changes.ErrRoot) {
				t.Errorf("error %v, want ErrRoot", err)
			}
			if len(j.steps) != 0 {
				t.Errorf("steps %q, want none", j.steps)
			}
		})
	}
}

func TestAMissingDirectoryIsNotFound(t *testing.T) {
	s, _, _ := newService("")
	if _, err := s.Restrict(t.Context(), parentID); !errors.Is(err, blobfs.ErrNotFound) {
		t.Errorf("error %v, want blobfs.ErrNotFound", err)
	}
}

func TestNewRequiresBoth(t *testing.T) {
	for _, c := range []struct {
		name string
		new  func()
		want string
	}{
		{"tree", func() { changes.New(nil, access.NewRelationships(&writer{})) }, "changes: New requires a Tree"},
		{"relationships", func() { changes.New(tree{}, nil) }, "changes: New requires a Relationships"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				if got := recover(); got != c.want {
					t.Errorf("panic %v, want %q", got, c.want)
				}
			}()
			c.new()
		})
	}
}
