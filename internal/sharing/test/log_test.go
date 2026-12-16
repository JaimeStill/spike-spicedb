package sharing_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
)

type logged struct {
	holder string
	role   sharing.Role
}

func newest(entries ...logged) sqltest.Response {
	r := sqltest.Response{Columns: []string{"id", "role"}}
	for _, e := range entries {
		r.Rows = append(r.Rows, []driver.Value{e.holder, string(e.role)})
	}
	return r
}

func TestAHolderIDIsWhatSpiceDBTakesForOneObject(t *testing.T) {
	for id, want := range map[string]bool{
		"paula":                   true,
		"0/_|-=+Z":                true,
		strings.Repeat("a", 1024): true,
		strings.Repeat("a", 1025): false,
		"":                        false,
		"*":                       false,
		"paula*":                  false,
		"paula@example":           false,
		"paula:admin":             false,
		"paula#member":            false,
		"pau la":                  false,
		"paula\n":                 false,
		"päula":                   false,
	} {
		if got := sharing.ValidHolderID(id); got != want {
			t.Errorf("%.20q, %d bytes, is valid: %v, want %v", id, len(id), got, want)
		}
	}
}

func TestTheLogRequiresTheNewestRoleAlone(t *testing.T) {
	touch, remove := access.Touch, access.Delete
	for name, c := range map[string]struct {
		newest sqltest.Response
		want   []access.Operation
	}{
		"a viewer":             {newest(logged{"staff", sharing.RoleViewer}), []access.Operation{touch, remove, remove}},
		"an editor":            {newest(logged{"staff", sharing.RoleEditor}), []access.Operation{remove, touch, remove}},
		"an owner":             {newest(logged{"staff", sharing.RoleOwner}), []access.Operation{remove, remove, touch}},
		"revoked":              {newest(logged{"staff", sharing.NoRole}), []access.Operation{remove, remove, remove}},
		"never changed by it":  {newest(), nil},
		"an entry for another": {newest(logged{"sales", sharing.RoleViewer}), nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newService(t, &engine{})
			got, err := s.Required(t.Context(), session(t, c.newest), file("plan"), members("staff"))
			if err != nil {
				t.Fatal(err)
			}
			var want []access.Update
			for i, operation := range c.want {
				relation := []string{"viewer", "editor", "owner"}[i]
				want = append(want, access.Update{Operation: operation, Relationship: relate(file("plan"), relation, members("staff"))})
			}
			if !slices.Equal(got, want) {
				t.Errorf("requires %+v, want %+v", got, want)
			}
		})
	}
}

func session(t *testing.T, responses ...sqltest.Response) sqlate.Session {
	t.Helper()
	pool, _ := sqltest.Open(t, responses...)
	return sqlate.Wrap(pool, sqltest.Dialect{})
}

func TestTheRootKeepsAnOwnerWhoIsAUser(t *testing.T) {
	root := directory(blobfs.RootID)
	owns := func(holders ...access.Subject) []access.Relationship {
		held := []access.Relationship{relate(root, "viewer", user("vera")), relate(directory("deep"), "owner", user("paula"))}
		for _, h := range holders {
			held = append(held, relate(root, "owner", h))
		}
		return held
	}
	olivia, omar := user("olivia"), user("omar")
	const viewer, owner, none = sharing.RoleViewer, sharing.RoleOwner, sharing.NoRole
	for name, c := range map[string]struct {
		held []access.Relationship
		log  scriptedLog
		on   access.Subject
		role sharing.Role
		want error
	}{
		"the last one, revoked":                     {owns(olivia), nil, olivia, none, sharing.ErrLastOwner},
		"the last one, lowered":                     {owns(olivia), nil, olivia, viewer, sharing.ErrLastOwner},
		"the last one, made owner again":            {owns(olivia), nil, olivia, owner, nil},
		"beside a group alone":                      {owns(members("admins"), olivia), nil, olivia, none, sharing.ErrLastOwner},
		"beside another":                            {owns(olivia, omar), nil, olivia, none, nil},
		"beside another, recorded as one":           {owns(olivia, omar), scriptedLog{"omar": owner}, olivia, none, nil},
		"beside one whose revoke isn't applied":     {owns(olivia, omar), scriptedLog{"omar": none}, olivia, none, sharing.ErrLastOwner},
		"beside one whose lowering isn't applied":   {owns(olivia, omar), scriptedLog{"omar": viewer}, olivia, none, sharing.ErrLastOwner},
		"beside one whose grant isn't applied":      {owns(olivia), scriptedLog{"omar": owner}, olivia, none, sharing.ErrLastOwner},
		"one whose own grant isn't applied":         {owns(), scriptedLog{"olivia": owner}, olivia, none, sharing.ErrLastOwner},
		"one whose own revoke isn't applied, again": {owns(olivia, omar), scriptedLog{"olivia": none}, olivia, none, nil},
		"a user who isn't one":                      {owns(olivia), nil, omar, viewer, nil},
		"a user who isn't one, with no owner":       {owns(members("admins")), nil, omar, none, nil},
		"a group":                                   {owns(members("admins"), olivia), nil, members("admins"), none, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := &engine{held: c.held, most: 100}
			s, _ := newService(t, e)
			var others []string
			for _, r := range c.held {
				if r.Resource == root && r.Relation == "owner" && r.Subject.Type == "user" && r.Subject != c.on {
					others = append(others, r.Subject.ID)
				}
			}
			log := session(t, c.log.newest(c.on.ID), c.log.newest(others...))
			err := s.KeepOwner(t.Context(), log, sharing.Entry{On: root, Holder: c.on, Role: c.role, By: "olivia"})
			if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			for i, f := range e.freshness {
				if f != access.Consistent() || e.asked[i].Relation != "owner" {
					t.Errorf("read %+v at %+v, want the owners fully consistent", e.asked[i], f)
				}
			}
		})
	}
}

type scriptedLog map[string]sharing.Role

func (l scriptedLog) newest(holders ...string) sqltest.Response {
	var found []logged
	for _, h := range holders {
		if role, ok := l[h]; ok {
			found = append(found, logged{h, role})
		}
	}
	return newest(found...)
}

func TestKeepingAnOwnerLooksPastAPageOfGroups(t *testing.T) {
	root := directory(blobfs.RootID)
	e := &engine{most: 1_000, held: []access.Relationship{relate(root, "owner", user("olivia"))}}
	for i := range 150 {
		e.held = append(e.held, relate(root, "owner", members(fmt.Sprint("group-", i))))
	}
	entry := sharing.Entry{On: root, Holder: user("olivia")}
	s, _ := newService(t, e)
	if err := s.KeepOwner(t.Context(), session(t, newest()), entry); !errors.Is(err, sharing.ErrLastOwner) {
		t.Errorf("beside 150 groups: got %v, want ErrLastOwner", err)
	}
	e.held = append(e.held, relate(root, "owner", user("omar")))
	if err := s.KeepOwner(t.Context(), session(t, newest(), newest()), entry); err != nil {
		t.Errorf("beside a user after them: got %v, want nil", err)
	}
}

func TestKeepingAnOwnerStopsAtTheFirstOther(t *testing.T) {
	root := directory(blobfs.RootID)
	e := &engine{most: 1_000}
	e.held = append(e.held, relate(root, "owner", user("olivia")))
	for i := range 250 {
		e.held = append(e.held, relate(root, "owner", user(fmt.Sprint("owner-", i))))
	}
	s, _ := newService(t, e)
	err := s.KeepOwner(t.Context(), session(t, newest(), newest()), sharing.Entry{On: root, Holder: user("olivia")})
	if err != nil || len(e.asked) != 1 || e.asked[0].Limit != 100 {
		t.Errorf("%v after asking %+v, want one read of 100", err, e.asked)
	}
}

func TestKeepingAnOwnerReportsWhyItFailed(t *testing.T) {
	down := errors.New("down")
	e := sharing.Entry{On: directory(blobfs.RootID), Holder: user("olivia")}
	s, _ := newService(t, &engine{err: down})
	if err := s.KeepOwner(t.Context(), session(t, newest()), e); !errors.Is(err, sharing.ErrUnanswered) || !errors.Is(err, down) {
		t.Errorf("the engine fails: got %v, want ErrUnanswered wrapping %v", err, down)
	}
	if err := s.KeepOwner(t.Context(), session(t, sqltest.Response{Err: down}), e); !errors.Is(err, down) || errors.Is(err, sharing.ErrUnanswered) {
		t.Errorf("PostgreSQL fails: got %v, want %v alone", err, down)
	}
}

type stalled struct{ engine }

func (*stalled) ReadRelationships(ctx context.Context, _ access.Freshness, _ access.Inspection) (access.RelationshipPage, error) {
	<-ctx.Done()
	return access.RelationshipPage{}, ctx.Err()
}

func TestKeepingAnOwnerGivesUpOnAStalledEngine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := sharing.New(session(t), access.NewInspector(&stalled{}))
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		err = s.KeepOwner(t.Context(), session(t, newest()), sharing.Entry{On: directory(blobfs.RootID), Holder: user("olivia")})
		if waited := time.Since(began); !errors.Is(err, sharing.ErrUnanswered) || !errors.Is(err, context.DeadlineExceeded) || waited != 2*time.Second {
			t.Errorf("got %v after %v, want ErrUnanswered for its deadline after 2s", err, waited)
		}
	})
}
