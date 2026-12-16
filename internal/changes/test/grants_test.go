package changes_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const (
	lockOwners  = "lock the root's owners"
	keepOwner   = "keep an owner"
	recordEntry = "record the entry"
)

type grants struct {
	*journal
	entries  []sharing.Entry
	last     error
	required []access.Update
	asked    []access.Subject
}

func (g *grants) LockOwners(ctx context.Context, tx *sqlate.Tx) error {
	return g.step(ctx, tx, lockOwners)
}

func (g *grants) KeepOwner(ctx context.Context, session sqlate.Session, _ sharing.Entry) error {
	g.inTransaction(session, keepOwner)
	if err := g.step(ctx, session, keepOwner); err != nil {
		return err
	}
	return g.last
}

func (g *grants) Record(ctx context.Context, session sqlate.Session, e sharing.Entry) error {
	g.inTransaction(session, recordEntry)
	g.entries = append(g.entries, e)
	return g.step(ctx, session, recordEntry)
}

func (g *grants) Required(_ context.Context, _ sqlate.Session, _ access.Resource, holder access.Subject) ([]access.Update, error) {
	g.asked = append(g.asked, holder)
	return g.required, nil
}

func entryOn(item access.Resource) sharing.Entry {
	return sharing.Entry{On: item, Holder: sharing.Group("staff"), Role: sharing.RoleEditor, By: "olivia"}
}

var granted = map[string]struct {
	on    access.Resource
	steps []string
}{
	"a directory": {child, []string{holdDirectory, holdGroup, recordEntry}},
	"a file":      {access.Resource{Type: "file", ID: fileID}, []string{holdFile, holdGroup, recordEntry}},
	"the root": {access.Resource{Type: "directory", ID: blobfs.RootID},
		[]string{holdDirectory, holdGroup, lockOwners, keepOwner, recordEntry}},
}

func TestAChangeToAGrantCommitsItsEntryWithItsEventThenIsApplied(t *testing.T) {
	for name, c := range granted {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			e := entryOn(c.on)
			token, err := f.service.ChangeGrant(t.Context(), e, readVersion)
			if err != nil || token != "written" {
				t.Fatalf("%q, %v, want the apply's token", token, err)
			}
			if want := slices.Concat([]string{"begin"}, c.steps, []string{recordEvent, "commit", apply}); !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
			if !slices.Equal(f.grants.entries, []sharing.Entry{e}) {
				t.Errorf("recorded %+v, want %+v once", f.grants.entries, e)
			}
			want := []accesspg.Change{{Item: c.on, Subject: e.Holder}}
			if !reflect.DeepEqual(f.applier.changes, want) {
				t.Errorf("applied %+v, want %+v", f.applier.changes, want)
			}
			if len(f.sink.events) != 1 || f.sink.events[0].Type != "spike.grant.changed" || f.sink.events[0].Subject != c.on.ID {
				t.Fatalf("the events are %+v, want one spike.grant.changed about %s", f.sink.events, c.on.ID)
			}
			var recorded accesspg.Change
			if err := json.Unmarshal(f.sink.events[0].Data, &recorded); err != nil || !reflect.DeepEqual(recorded, want[0]) {
				t.Errorf("the event holds %+v, %v, want %+v", recorded, err, want[0])
			}
		})
	}
}

func TestAChangeToAGrantThatDoesNotCommitIsNotApplied(t *testing.T) {
	for name, c := range granted {
		steps := slices.Concat([]string{"begin"}, c.steps, []string{recordEvent})
		for i, failing := range steps[1:] {
			t.Run(name+" fails to "+failing, func(t *testing.T) {
				f := newFixture(t)
				f.failing = failing
				if token, err := f.service.ChangeGrant(t.Context(), entryOn(c.on), readVersion); err == nil || errors.Is(err, changes.ErrNotApplied) || errors.Is(err, changes.ErrUncertain) || token != "" {
					t.Errorf("%q, %v, want no token and an error that says nothing was recorded", token, err)
				}
				if want := append(slices.Clone(steps[:i+2]), "rollback"); !slices.Equal(f.steps(), want) {
					t.Errorf("steps %q, want %q", f.steps(), want)
				}
			})
		}
	}
}

func TestARefusedChangeToAGrantRecordsNothing(t *testing.T) {
	for name, c := range granted {
		t.Run(name+" at a stale version", func(t *testing.T) {
			f := newFixture(t)
			if _, err := f.service.ChangeGrant(t.Context(), entryOn(c.on), readVersion-1); !errors.Is(err, tree.ErrStale) {
				t.Errorf("error %v, want tree.ErrStale", err)
			}
			if want := []string{"begin", "rollback"}; !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
		})
	}
	t.Run("the root's last owner", func(t *testing.T) {
		f := newFixture(t)
		f.grants.last = sharing.ErrLastOwner
		if _, err := f.service.ChangeGrant(t.Context(), entryOn(granted["the root"].on), readVersion); !errors.Is(err, sharing.ErrLastOwner) {
			t.Errorf("error %v, want sharing.ErrLastOwner", err)
		}
		if want := []string{"begin", holdDirectory, holdGroup, lockOwners, keepOwner, "rollback"}; !slices.Equal(f.steps(), want) {
			t.Errorf("steps %q, want %q", f.steps(), want)
		}
	})
}

func TestAGrantToAMissingGroupRecordsNothingAndARevokeFromOneDoes(t *testing.T) {
	for name, c := range granted {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.known.missing = true
			e := entryOn(c.on)
			if _, err := f.service.ChangeGrant(t.Context(), e, readVersion); !errors.Is(err, groups.ErrNotFound) {
				t.Errorf("error %v, want groups.ErrNotFound", err)
			}
			if want := []string{"begin", c.steps[0], holdGroup, "rollback"}; !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
			e.Role = sharing.NoRole
			if token, err := f.service.ChangeGrant(t.Context(), e, readVersion); err != nil || token != "written" {
				t.Errorf("the revoke: %q, %v, want the apply's token", token, err)
			}
			if !slices.Equal(f.grants.entries, []sharing.Entry{e}) {
				t.Errorf("recorded %+v, want the revoke alone", f.grants.entries)
			}
		})
	}
}

func TestAGrantToAUserLooksForNoGroup(t *testing.T) {
	f := newFixture(t)
	f.known.missing = true
	e := entryOn(child)
	e.Holder = sharing.User("paula")
	if _, err := f.service.ChangeGrant(t.Context(), e, readVersion); err != nil {
		t.Error(err)
	}
	if slices.Contains(f.steps(), holdGroup) {
		t.Errorf("steps %q, want none that holds a group", f.steps())
	}
}

func TestAChangeReadsWhatCommittedWhileItWaitedForItsLocks(t *testing.T) {
	f := newFixture(t)
	if _, err := f.service.ChangeGrant(t.Context(), entryOn(granted["the root"].on), readVersion); err != nil {
		t.Fatal(err)
	}
	if got := f.log.Calls()[0].TxOptions.Isolation; got != driver.IsolationLevel(sql.LevelReadCommitted) {
		t.Errorf("the transaction begins at isolation %v, want read committed", got)
	}
}

func TestStateRequiresOneHoldersGrantAloneAndAnItemsLinksAlone(t *testing.T) {
	staff := sharing.Group("staff")
	update := access.Update{Operation: access.Touch, Relationship: access.Relationship{Resource: child, Relation: "viewer", Subject: staff}}
	g := &grants{required: []access.Update{update}}
	state := changes.State(&records{}, &known{}, g)

	got, err := state(t.Context(), nil, child, staff)
	if err != nil || !slices.Equal(got, g.required) || !slices.Equal(g.asked, []access.Subject{staff}) {
		t.Errorf("for one holder: %+v, %v, after asking about %+v, want %+v about %+v", got, err, g.asked, g.required, staff)
	}
	g.asked = nil
	if got, err := state(t.Context(), nil, child, access.Subject{}); err != nil || slices.Contains(got, update) || len(g.asked) != 0 {
		t.Errorf("for the item: %+v, %v, after asking about %+v, want its links and no holder", got, err, g.asked)
	}
	if got, err := state(t.Context(), nil, access.Resource{Type: "directory", ID: blobfs.RootID}, staff); err != nil || !slices.Equal(got, g.required) {
		t.Errorf("on the root: %+v, %v, want %+v", got, err, g.required)
	}
	g.asked = nil
	if got, err := state(t.Context(), nil, access.Resource{Type: "directory", ID: parentID}, staff); err != nil || got != nil || len(g.asked) != 0 {
		t.Errorf("on a missing directory: %+v, %v, after asking about %+v, want nothing", got, err, g.asked)
	}
}

func TestStateGivesADeletedGroupNoRoleAndLeavesAnUnrecordedOneAlone(t *testing.T) {
	grant := func(operation access.Operation, relation string, holder access.Subject) access.Update {
		return access.Update{Operation: operation, Relationship: access.Relationship{Resource: child, Relation: relation, Subject: holder}}
	}
	staff, nora := sharing.Group(groupID), sharing.User("nora")
	unreachable := errors.New("the database is unreachable")
	for name, c := range map[string]struct {
		known          known
		holder         access.Subject
		required, want []access.Update
		held           []string
		err            error
	}{
		"a group's role": {known{}, staff,
			[]access.Update{grant(access.Delete, "owner", staff), grant(access.Touch, "viewer", staff)},
			[]access.Update{grant(access.Delete, "owner", staff), grant(access.Touch, "viewer", staff)}, []string{groupID}, nil},
		"a deleted group's role": {known{missing: true}, staff,
			[]access.Update{grant(access.Delete, "owner", staff), grant(access.Touch, "viewer", staff)},
			[]access.Update{grant(access.Delete, "owner", staff), grant(access.Delete, "viewer", staff)}, []string{groupID}, nil},
		"a missing group with no entry": {known{missing: true}, staff, nil, nil, []string{groupID}, nil},
		"a group no one can look up":    {known{err: unreachable}, staff, []access.Update{grant(access.Touch, "viewer", staff)}, nil, []string{groupID}, unreachable},
		"a user's role": {known{missing: true}, nora,
			[]access.Update{grant(access.Touch, "viewer", nora)}, []access.Update{grant(access.Touch, "viewer", nora)}, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := changes.State(&records{}, &c.known, &grants{required: c.required})(t.Context(), nil, child, c.holder)
			if !errors.Is(err, c.err) || !slices.Equal(got, c.want) {
				t.Errorf("requires %+v, %v, want %+v, %v", got, err, c.want, c.err)
			}
			if !slices.Equal(c.known.held, c.held) {
				t.Errorf("held %q, want %q", c.known.held, c.held)
			}
		})
	}
}
