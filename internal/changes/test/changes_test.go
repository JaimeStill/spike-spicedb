package changes_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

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

type authority struct {
	*journal
	links []*v1.Relationship
}

func (a *authority) Touch(_ context.Context, rs []*v1.Relationship) (*v1.ZedToken, error) {
	a.links = append(a.links, rs...)
	return &v1.ZedToken{Token: "touched"}, a.step("touch access_parent")
}

func (a *authority) Delete(_ context.Context, rs []*v1.Relationship) (*v1.ZedToken, error) {
	a.links = append(a.links, rs...)
	return &v1.ZedToken{Token: "deleted"}, a.step("delete access_parent")
}

func newService(failing string) (*changes.Service, *journal, *authority) {
	j := &journal{failing: failing}
	a := &authority{journal: j}
	return changes.New(tree{j}, a), j, a
}

func TestRestrictRemovesTheLinkBeforeRecording(t *testing.T) {
	s, j, a := newService("")
	token, err := s.Restrict(t.Context(), childID)
	if err != nil {
		t.Fatalf("Restrict: %v", err)
	}
	if want := []string{"delete access_parent", "record the restriction"}; !slices.Equal(j.steps, want) {
		t.Errorf("steps %q, want %q", j.steps, want)
	}
	if token.GetToken() != "deleted" {
		t.Errorf("token %q, want the delete's", token.GetToken())
	}
	assertLink(t, a.links)
}

func TestUnrestrictRemovesTheRecordBeforeLinking(t *testing.T) {
	s, j, a := newService("")
	token, err := s.Unrestrict(t.Context(), childID)
	if err != nil {
		t.Fatalf("Unrestrict: %v", err)
	}
	if want := []string{"remove the restriction", "touch access_parent"}; !slices.Equal(j.steps, want) {
		t.Errorf("steps %q, want %q", j.steps, want)
	}
	if token.GetToken() != "touched" {
		t.Errorf("token %q, want the touch's", token.GetToken())
	}
	assertLink(t, a.links)
}

func assertLink(t *testing.T, links []*v1.Relationship) {
	t.Helper()
	if len(links) != 1 {
		t.Fatalf("%d relationships written, want 1", len(links))
	}
	l := links[0]
	if l.Resource.ObjectType != "directory" || l.Resource.ObjectId != childID || l.Relation != "access_parent" ||
		l.Subject.Object.ObjectType != "directory" || l.Subject.Object.ObjectId != parentID || l.Subject.OptionalRelation != "" {
		t.Errorf("wrote %v, want the directory's access_parent to its parent", l)
	}
}

func TestAChangeStoppedAtItsFirstStepTakesNoSecond(t *testing.T) {
	for _, c := range []struct {
		name    string
		failing string
		run     func(*changes.Service, context.Context, string) (*v1.ZedToken, error)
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
	for name, run := range map[string]func(*changes.Service, context.Context, string) (*v1.ZedToken, error){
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
		{"tree", func() { changes.New(nil, &authority{}) }, "changes: New requires a Tree"},
		{"authority", func() { changes.New(tree{}, nil) }, "changes: New requires an Authority"},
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
