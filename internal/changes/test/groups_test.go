package changes_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
)

const (
	groupID = "01a275db-9d2e-70a4-ac85-90dc5cc3327a"

	createGroup = "create the group"
	renameGroup = "rename the group"
	holdGroup   = "hold the group"
	lockNesting = "lock the nesting"
	nestGroup   = "nest the group"
	unnestGroup = "take the group out"
	deleteGroup = "delete the group"

	innerID = "01a275db-9d2e-70a4-ac85-90dc5cc3327b"
)

type known struct {
	*journal
	missing bool
	gone    []string
	held    []string
	taken   bool
	err     error
	nestErr error
	nested  bool
	links   [][2]string
}

func (k *known) refusal() error {
	if k.missing {
		return groups.ErrNotFound
	}
	if k.taken {
		return groups.ErrNameTaken
	}
	return k.err
}

func (k *known) Create(ctx context.Context, session sqlate.Session, name string) (groups.Group, error) {
	k.inTransaction(session, createGroup)
	if err := k.step(ctx, session, createGroup); err != nil {
		return groups.Group{}, err
	}
	return groups.Group{ID: groupID, Name: name}, k.refusal()
}

func (k *known) Rename(ctx context.Context, session sqlate.Session, _, _ string) error {
	k.inTransaction(session, renameGroup)
	if err := k.step(ctx, session, renameGroup); err != nil {
		return err
	}
	return k.refusal()
}

func (k *known) Find(context.Context, sqlate.Session, string) (groups.Group, error) {
	return groups.Group{ID: groupID}, k.refusal()
}

func (k *known) Hold(ctx context.Context, session sqlate.Session, id string) error {
	k.held = append(k.held, id)
	if k.journal != nil {
		k.inTransaction(session, holdGroup)
		if err := k.step(ctx, session, holdGroup); err != nil {
			return err
		}
	}
	if slices.Contains(k.gone, id) {
		return groups.ErrNotFound
	}
	return k.refusal()
}

func (k *known) Delete(ctx context.Context, session sqlate.Session, _ string) error {
	k.inTransaction(session, deleteGroup)
	if err := k.step(ctx, session, deleteGroup); err != nil {
		return err
	}
	return k.refusal()
}

func (k *known) LockNesting(ctx context.Context, tx *sqlate.Tx) error {
	return k.step(ctx, tx, lockNesting)
}

func (k *known) Nest(ctx context.Context, session sqlate.Session, groupID, memberID string) error {
	k.inTransaction(session, nestGroup)
	k.links = append(k.links, [2]string{groupID, memberID})
	if err := k.step(ctx, session, nestGroup); err != nil {
		return err
	}
	return k.nestErr
}

func (k *known) Unnest(ctx context.Context, session sqlate.Session, groupID, memberID string) error {
	k.inTransaction(session, unnestGroup)
	k.links = append(k.links, [2]string{groupID, memberID})
	return k.step(ctx, session, unnestGroup)
}

func (k *known) Nested(context.Context, sqlate.Session, string, string) (bool, error) {
	return k.nested, k.err
}

var recorded = map[string]struct {
	step string
	run  func(context.Context, *changes.Service) error
}{
	"a create": {createGroup, func(ctx context.Context, s *changes.Service) error {
		created, err := s.CreateGroup(ctx, "staff")
		if err == nil && created != (groups.Group{ID: groupID, Name: "staff"}) {
			return errors.New("the group created isn't the one recorded")
		}
		return err
	}},
	"a rename": {renameGroup, func(ctx context.Context, s *changes.Service) error {
		return s.RenameGroup(ctx, groupID, "everyone")
	}},
}

func TestAGroupsRecordCommitsWithNoEntryNoEventAndNoApply(t *testing.T) {
	for name, c := range recorded {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if err := c.run(t.Context(), f.service); err != nil {
				t.Fatal(err)
			}
			if want := []string{"begin", c.step, "commit"}; !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
		})
	}
}

func TestAGroupsRecordThatIsRefusedOrFailsSaysSo(t *testing.T) {
	for name, c := range recorded {
		for of, refusal := range map[string]struct {
			known known
			want  error
		}{
			"a missing group": {known{missing: true}, groups.ErrNotFound},
			"a taken name":    {known{taken: true}, groups.ErrNameTaken},
		} {
			t.Run(name+" of "+of, func(t *testing.T) {
				f := newFixture(t)
				f.known.missing, f.known.taken = refusal.known.missing, refusal.known.taken
				if err := c.run(t.Context(), f.service); !errors.Is(err, refusal.want) || errors.Is(err, changes.ErrUncertain) {
					t.Errorf("error %v, want %v and no ErrUncertain", err, refusal.want)
				}
				if want := []string{"begin", c.step, "rollback"}; !slices.Equal(f.steps(), want) {
					t.Errorf("steps %q, want %q", f.steps(), want)
				}
			})
		}
		t.Run(name+" whose commit fails", func(t *testing.T) {
			f := newFixture(t)
			f.log.FailCommit = sqlate.ErrConnectionFailed
			if err := c.run(t.Context(), f.service); !errors.Is(err, changes.ErrUncertain) {
				t.Errorf("error %v, want ErrUncertain", err)
			}
		})
	}
}

var memberships = map[string]struct {
	entry  sharing.Entry
	record []string
}{
	"an add": {
		sharing.Entry{On: sharing.GroupResource(groupID), Holder: sharing.User("nora"), Role: sharing.RoleMember, By: "olivia"},
		[]string{holdGroup},
	},
	"a removal": {
		sharing.Entry{On: sharing.GroupResource(groupID), Holder: sharing.User("nora"), Role: sharing.NoRole, By: "olivia"},
		[]string{holdGroup},
	},
	"an add of a group": {
		sharing.Entry{On: sharing.GroupResource(groupID), Holder: sharing.Group(innerID), Role: sharing.RoleMember, By: "olivia"},
		[]string{lockNesting, holdGroup, holdGroup, nestGroup},
	},
	"a removal of a group": {
		sharing.Entry{On: sharing.GroupResource(groupID), Holder: sharing.Group(innerID), Role: sharing.NoRole, By: "olivia"},
		[]string{lockNesting, holdGroup, unnestGroup},
	},
}

func TestAChangeToAMembershipCommitsItsEntryWithItsEventThenIsApplied(t *testing.T) {
	for name, c := range memberships {
		e := c.entry
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			token, err := f.service.ChangeMember(t.Context(), e)
			if err != nil || token != "written" {
				t.Fatalf("%q, %v, want the apply's token", token, err)
			}
			if want := slices.Concat([]string{"begin"}, c.record, []string{recordEntry, recordEvent, "commit", apply}); !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
			var links [][2]string
			if e.Holder.Type == "group" {
				links = [][2]string{{groupID, innerID}}
			}
			if !slices.Equal(f.known.links, links) {
				t.Errorf("the links changed are %q, want %q", f.known.links, links)
			}
			if !slices.Equal(f.grants.entries, []sharing.Entry{e}) {
				t.Errorf("recorded %+v, want %+v once", f.grants.entries, e)
			}
			want := accesspg.Change{Item: e.On, Subject: e.Holder}
			if !reflect.DeepEqual(f.applier.changes, []accesspg.Change{want}) {
				t.Errorf("applied %+v, want %+v", f.applier.changes, want)
			}
			if len(f.sink.events) != 1 || f.sink.events[0].Type != "spike.membership.changed" || f.sink.events[0].Subject != groupID {
				t.Fatalf("the events are %+v, want one spike.membership.changed about %s", f.sink.events, groupID)
			}
			var held accesspg.Change
			if err := json.Unmarshal(f.sink.events[0].Data, &held); err != nil || !reflect.DeepEqual(held, want) {
				t.Errorf("the event holds %+v, %v, want %+v", held, err, want)
			}
		})
	}
}

func TestAChangeToAMembershipThatDoesNotCommitIsNotApplied(t *testing.T) {
	for name, c := range memberships {
		e, steps := c.entry, slices.Concat([]string{"begin"}, c.record, []string{recordEntry, recordEvent})
		for _, failing := range slices.Compact(slices.Clone(steps[1:])) {
			t.Run(name+" fails to "+failing, func(t *testing.T) {
				f := newFixture(t)
				f.failing = failing
				if token, err := f.service.ChangeMember(t.Context(), e); err == nil || errors.Is(err, changes.ErrNotApplied) || errors.Is(err, changes.ErrUncertain) || token != "" {
					t.Errorf("%q, %v, want no token and an error that says nothing was recorded", token, err)
				}
				if want := append(slices.Clone(steps[:slices.Index(steps, failing)+1]), "rollback"); !slices.Equal(f.steps(), want) {
					t.Errorf("steps %q, want %q", f.steps(), want)
				}
			})
		}
		t.Run(name+" in a missing group", func(t *testing.T) {
			f := newFixture(t)
			f.known.missing = true
			if _, err := f.service.ChangeMember(t.Context(), e); !errors.Is(err, groups.ErrNotFound) {
				t.Errorf("error %v, want groups.ErrNotFound", err)
			}
			if want := slices.Concat(steps[:slices.Index(steps, holdGroup)+1], []string{"rollback"}); !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
		})
		t.Run(name+" that SpiceDB doesn't take", func(t *testing.T) {
			f := newFixture(t)
			f.applier.err = errApply
			if _, err := f.service.ChangeMember(t.Context(), e); !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, errApply) {
				t.Errorf("error %v, want ErrNotApplied wrapping %v", err, errApply)
			}
		})
	}
}

func TestARefusedNestingRecordsNothing(t *testing.T) {
	for _, refusal := range []error{groups.ErrCycle, groups.ErrChainTooLong} {
		t.Run(refusal.Error(), func(t *testing.T) {
			f := newFixture(t)
			f.known.nestErr = refusal
			if _, err := f.service.ChangeMember(t.Context(), memberships["an add of a group"].entry); !errors.Is(err, refusal) || errors.Is(err, changes.ErrUncertain) {
				t.Errorf("error %v, want %v and no ErrUncertain", err, refusal)
			}
			if want := []string{"begin", lockNesting, holdGroup, holdGroup, nestGroup, "rollback"}; !slices.Equal(f.steps(), want) {
				t.Errorf("steps %q, want %q", f.steps(), want)
			}
		})
	}
}

func TestStateRequiresANestingAsTheRecordHoldsIt(t *testing.T) {
	staff, inner := sharing.GroupResource(groupID), sharing.Group(innerID)
	unreachable := errors.New("the database is unreachable")
	for name, c := range map[string]struct {
		known known
		want  access.Operation
		err   error
	}{
		"nested":                       {known{nested: true}, access.Touch, nil},
		"not nested":                   {known{}, access.Delete, nil},
		"not nested as it was deleted": {known{gone: []string{innerID}}, access.Delete, nil},
		"no answer":                    {known{err: unreachable}, 0, unreachable},
	} {
		t.Run(name, func(t *testing.T) {
			var want []access.Update
			if c.err == nil {
				want = []access.Update{{Operation: c.want, Relationship: access.Relationship{Resource: staff, Relation: "member", Subject: inner}}}
			}
			g := &grants{}
			got, err := changes.State(&records{}, &c.known, g)(t.Context(), nil, staff, inner)
			if !errors.Is(err, c.err) || !slices.Equal(got, want) {
				t.Errorf("requires %+v, %v, want %+v, %v", got, err, want, c.err)
			}
			if len(g.asked) != 0 {
				t.Errorf("the log was asked about %+v", g.asked)
			}
			if c.err == nil && !slices.Equal(c.known.held, []string{innerID}) {
				t.Errorf("held %q, want the member alone, %s", c.known.held, innerID)
			}
		})
	}
	if got, err := changes.State(&records{}, &known{missing: true}, &grants{})(t.Context(), nil, staff, inner); err != nil || got != nil {
		t.Errorf("of a missing group it requires %+v, %v, want nothing", got, err)
	}
}

func TestStateRequiresOneMembershipAloneAndNothingOfAMissingGroup(t *testing.T) {
	staff, nora := sharing.GroupResource(groupID), sharing.User("nora")
	update := access.Update{Operation: access.Delete, Relationship: access.Relationship{Resource: staff, Relation: "member", Subject: nora}}
	unreachable := errors.New("the database is unreachable")
	for name, c := range map[string]struct {
		known  known
		holder access.Subject
		want   []access.Update
		err    error
	}{
		"one member":                {known{}, nora, []access.Update{update}, nil},
		"the group itself":          {known{}, access.Subject{}, nil, nil},
		"a member of a missing one": {known{missing: true}, nora, nil, nil},
		"a missing group itself":    {known{missing: true}, access.Subject{}, nil, nil},
		"no answer":                 {known{err: unreachable}, nora, nil, unreachable},
	} {
		t.Run(name, func(t *testing.T) {
			g := &grants{required: []access.Update{update}}
			got, err := changes.State(&records{}, &c.known, g)(t.Context(), nil, staff, c.holder)
			if !errors.Is(err, c.err) || !slices.Equal(got, c.want) {
				t.Errorf("requires %+v, %v, want %+v, %v", got, err, c.want, c.err)
			}
			if asked := len(g.asked) != 0; asked != (c.want != nil) {
				t.Errorf("the log was asked about %+v", g.asked)
			}
		})
	}
}

func TestAGroupsDeleteCommitsUnderTheNestingsLockThenClearsTheGroup(t *testing.T) {
	f := newFixture(t)
	if err := f.service.DeleteGroup(t.Context(), groupID); err != nil {
		t.Fatal(err)
	}
	if want := []string{"begin", lockNesting, deleteGroup, "commit", clearItem}; !slices.Equal(f.steps(), want) {
		t.Errorf("steps %q, want %q", f.steps(), want)
	}
	if want := []access.Resource{sharing.GroupResource(groupID)}; !slices.Equal(f.applier.cleared, want) {
		t.Errorf("cleared %v, want %v", f.applier.cleared, want)
	}
	if len(f.sink.events)+len(f.applier.changes)+len(f.grants.entries) != 0 {
		t.Errorf("the delete recorded %v and %v and applied %v, want none", f.sink.events, f.grants.entries, f.applier.changes)
	}
}

func TestAGroupsDeleteThatDoesNotCommitClearsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		failing   string
		missing   bool
		steps     []string
		want      error
		uncertain bool
	}{
		"a missing group":      {"", true, []string{"begin", lockNesting, deleteGroup, "rollback"}, groups.ErrNotFound, false},
		"a lock it can't take": {lockNesting, false, []string{"begin", lockNesting, "rollback"}, nil, false},
		"a delete that fails":  {deleteGroup, false, []string{"begin", lockNesting, deleteGroup, "rollback"}, nil, false},
		"a commit that fails":  {"commit", false, []string{"begin", lockNesting, deleteGroup, "commit"}, changes.ErrUncertain, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.failing, f.known.missing = c.failing, c.missing
			if c.failing == "commit" {
				f.log.FailCommit = sqlate.ErrConnectionFailed
			}
			err := f.service.DeleteGroup(t.Context(), groupID)
			if err == nil || c.want != nil && !errors.Is(err, c.want) || errors.Is(err, changes.ErrNotApplied) || errors.Is(err, changes.ErrUncertain) != c.uncertain {
				t.Errorf("error %v, want %v, uncertain %v, and never ErrNotApplied", err, c.want, c.uncertain)
			}
			if !slices.Equal(f.steps(), c.steps) {
				t.Errorf("steps %q, want %q", f.steps(), c.steps)
			}
		})
	}
}

func TestAGroupsDeleteThatSpiceDBMissesSaysItIsNotApplied(t *testing.T) {
	f := newFixture(t)
	f.applier.err = errApply
	err := f.service.DeleteGroup(t.Context(), groupID)
	if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, errApply) || errors.Is(err, changes.ErrUncertain) {
		t.Errorf("error %v, want ErrNotApplied wrapping %v", err, errApply)
	}
}

func TestAMembershipWhoseGroupWasDeletedBeforeItsApplyNamesTheGroupMissing(t *testing.T) {
	f := newFixture(t)
	f.applier.token = ""
	_, err := f.service.ChangeMember(t.Context(), memberships["an add"].entry)
	if !errors.Is(err, groups.ErrNotFound) || errors.Is(err, changes.ErrNotApplied) {
		t.Errorf("error %v, want groups.ErrNotFound", err)
	}
}
