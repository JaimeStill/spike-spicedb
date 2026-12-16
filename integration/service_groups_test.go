//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const noGroupDetail = "no group has that id"

func groupPath(id string) string { return "/api/groups/" + id }

func (s running) nameGroup(t *testing.T, caller, path, name string) *webtest.Response {
	t.Helper()
	return s.Post(t, path, map[string]any{"name": name}, calledBy(caller))
}

func (s *servedTree) createGroup(t *testing.T, name string) string {
	t.Helper()
	created := webtest.Decode[groups.Group](t, s.nameGroup(t, s.owner, "/api/groups", name), http.StatusCreated)
	if created.Name != name || created.ID == "" {
		t.Fatalf("created %+v, want a group named %s", created, name)
	}
	return created.ID
}

func (s running) changeMember(t *testing.T, caller, group, operation string, member access.Subject) *webtest.Response {
	t.Helper()
	return s.Post(t, groupPath(group)+"/"+operation, map[string]any{"member": holderOf(member)}, calledBy(caller))
}

func (s running) add(t *testing.T, caller, group string, member access.Subject) *webtest.Response {
	t.Helper()
	return s.changeMember(t, caller, group, "add", member)
}

func (s running) remove(t *testing.T, caller, group string, member access.Subject) *webtest.Response {
	t.Helper()
	return s.changeMember(t, caller, group, "remove", member)
}

type memberPage struct {
	Items []listedReference
	Size  int
	Total *int
	More  bool
	Next  string
}

func (s *servedTree) membersOf(t *testing.T, group string, size int) []listedReference {
	t.Helper()
	members := []listedReference{}
	for cursor, more := "", true; more; {
		path := fmt.Sprintf("%s/members?size=%d&cursor=%s", groupPath(group), size, url.QueryEscape(cursor))
		page := webtest.Decode[memberPage](t, s.as(t, s.owner, path), http.StatusOK)
		if len(page.Items) > size || page.More != (page.Next != "") || page.More && len(page.Items) != size || page.Total != nil {
			t.Fatalf("the members, %d to a page: %+v", size, page)
		}
		members, cursor, more = append(members, page.Items...), page.Next, page.More
	}
	return members
}

func expectMembers(t *testing.T, got []listedReference, want ...listedReference) {
	t.Helper()
	byID := func(a, b listedReference) int { return strings.Compare(a.Kind+a.ID, b.Kind+b.ID) }
	slices.SortFunc(got, byID)
	slices.SortFunc(want, byID)
	if !slices.Equal(got, want) {
		t.Errorf("the members are %v, want %v", got, want)
	}
}

func TestAddingAMemberOpensWhatTheGroupWasGranted(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	projects := s.resource("/projects")
	group, nora := s.createGroup(t, "engineering"), userSubject(newID())
	staff := sharing.GroupResource(group)
	for path, role := range map[string]string{"/projects": "viewer", "/payroll/salaries.md": "editor"} {
		s.grantRole(t, s.owner, s.paths[path], sharing.Group(group), role).Expect(t, http.StatusNoContent)
		expectRoles(t, s.resource(path), sharing.Group(group), role)
	}
	if got := s.logOf(t, projects); !slices.Equal(got, []logEntry{{"group", group, "viewer", s.owner}}) {
		t.Errorf("the grant's entries are %v", got)
	}
	opens := func(status int) {
		t.Helper()
		for _, path := range []string{"/projects", "/projects/roadmap.md", "/payroll/salaries.md"} {
			s.as(t, nora.ID, s.paths[path]).Expect(t, status)
		}
		s.as(t, nora.ID, s.paths["/payroll"]).Expect(t, http.StatusNotFound)
	}
	opens(http.StatusNotFound)

	var log []logEntry
	for _, operation := range []string{"add", "add", "remove", "remove", "add"} {
		s.changeMember(t, s.owner, group, operation, nora).Expect(t, http.StatusNoContent)
		if operation == "add" {
			opens(http.StatusOK)
			expectRoles(t, staff, nora, "member")
			expectMembers(t, s.membersOf(t, group, 10), listedReference{"user", nora.ID})
			log = append(log, logEntry{"user", nora.ID, "member", s.owner})
		} else {
			opens(http.StatusNotFound)
			expectRoles(t, staff, nora)
			expectMembers(t, s.membersOf(t, group, 10))
			log = append(log, logEntry{"user", nora.ID, "revoked", s.owner})
		}
		if got := s.logOf(t, staff); !slices.Equal(got, log) {
			t.Errorf("the log holds\n%v\nwant\n%v", got, log)
		}
		if n := s.eventsAbout(t, group); n != len(log) {
			t.Errorf("after %d changes, %d events", len(log), n)
		}
	}
	s.revoke(t, s.owner, s.paths["/projects"], sharing.Group(group)).Expect(t, http.StatusNoContent)
	s.as(t, nora.ID, s.paths["/projects"]).Expect(t, http.StatusNotFound)
}

func TestAChangeAlreadyMadeToAMembershipIsAppliedAgain(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	group, inner := s.createGroup(t, "staff"), s.createGroup(t, "engineering")
	staff, members := sharing.GroupResource(group), []access.Subject{userSubject(newID()), sharing.Group(inner)}
	repeated := func(operation string, undo access.Operation, want ...string) {
		t.Helper()
		for _, member := range members {
			s.changeMember(t, s.owner, group, operation, member).Expect(t, http.StatusNoContent)
		}
		processtest.WaitFor(t, "the relay to finish each "+operation, func() bool { return s.unpublishedEvents(t) == 0 })
		for _, member := range members {
			s.grant(t, undo, staff, "member", member)
			s.changeMember(t, s.owner, group, operation, member).Expect(t, http.StatusNoContent)
			expectRoles(t, staff, member, want...)
		}
	}
	repeated("add", access.Delete, "member")
	repeated("remove", access.Touch)
}

func TestAnImportedMemberStaysUntilItIsChanged(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	group, imported, other := s.createGroup(t, "staff"), userSubject(newID()), userSubject(newID())
	staff := sharing.GroupResource(group)
	s.grant(t, access.Touch, staff, "member", imported)
	s.add(t, s.owner, group, other).Expect(t, http.StatusNoContent)
	s.remove(t, s.owner, group, other).Expect(t, http.StatusNoContent)
	s.nameGroup(t, s.owner, groupPath(group)+"/rename", "everyone").Expect(t, http.StatusNoContent)
	processtest.WaitFor(t, "the relay to apply every change again", func() bool { return s.unpublishedEvents(t) == 0 })
	expectMembers(t, s.membersOf(t, group, 10), listedReference{"user", imported.ID})
	s.remove(t, s.owner, group, imported).Expect(t, http.StatusNoContent)
	expectRoles(t, staff, imported)
}

func TestAMemberListPagesUsersAndGroups(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	group, empty := s.createGroup(t, "staff"), s.createGroup(t, "empty")
	inner, beneath := newID(), userSubject(newID())
	s.grant(t, access.Touch, sharing.GroupResource(group), "member", sharing.Group(inner))
	s.grant(t, access.Touch, sharing.GroupResource(inner), "member", beneath)
	want := []listedReference{{"group", inner}}
	for range 4 {
		member := userSubject(newID())
		s.add(t, s.owner, group, member).Expect(t, http.StatusNoContent)
		want = append(want, listedReference{"user", member.ID})
	}
	for size := 1; size <= len(want)+1; size++ {
		expectMembers(t, s.membersOf(t, group, size), slices.Clone(want)...)
	}
	expectMembers(t, s.membersOf(t, empty, 10))

	first := webtest.Decode[memberPage](t, s.as(t, s.owner, groupPath(group)+"/members?size=2"), http.StatusOK)
	next := "/members?size=10&cursor=" + url.QueryEscape(first.Next)
	_ = s.as(t, s.owner, groupPath(empty)+next).Problem(t, http.StatusBadRequest)
	s.remove(t, s.owner, group, userSubject(want[4].ID)).Expect(t, http.StatusNoContent)
	rest := webtest.Decode[memberPage](t, s.as(t, s.owner, groupPath(group)+next), http.StatusOK)
	expectMembers(t, append(first.Items, rest.Items...), slices.Clone(want)...)
	expectMembers(t, s.membersOf(t, group, 10), slices.Clone(want[:4])...)
}

type groupPage struct {
	Items []groups.Group
	Total int
	More  bool
	Next  string
}

func (s *servedTree) allGroups(t *testing.T, caller string, size int) []groups.Group {
	t.Helper()
	all := []groups.Group{}
	for cursor, more := "", true; more; {
		page := webtest.Decode[groupPage](t, s.as(t, caller, fmt.Sprintf("/api/groups?size=%d&cursor=%s", size, url.QueryEscape(cursor))), http.StatusOK)
		if all = append(all, page.Items...); len(page.Items) > size || page.More != (page.Next != "") || page.More && len(page.Items) != size || len(all) > page.Total {
			t.Fatalf("the groups, %d to a page: %+v", size, page)
		}
		if cursor, more = page.Next, page.More; !more && len(all) != page.Total {
			t.Errorf("%d groups are listed, and the total is %d", len(all), page.Total)
		}
	}
	return all
}

func TestAnyCallerListsEveryGroupByName(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	if got := s.allGroups(t, s.stranger, 10); len(got) != 0 {
		t.Errorf("a new service lists %v", got)
	}
	var want []groups.Group
	for _, name := range []string{"staff", "Staff", "engineering", "équipe"} {
		want = append(want, groups.Group{ID: s.createGroup(t, name), Name: name})
	}
	s.nameGroup(t, s.owner, groupPath(want[0].ID)+"/rename", "all staff").Expect(t, http.StatusNoContent)
	s.nameGroup(t, s.owner, groupPath(want[0].ID)+"/rename", "all staff").Expect(t, http.StatusNoContent)
	want[0].Name = "all staff"
	slices.SortFunc(want, func(a, b groups.Group) int { return strings.Compare(a.Name, b.Name) })
	for size := 1; size <= len(want)+1; size++ {
		for _, caller := range []string{s.stranger, s.owner} {
			if got := s.allGroups(t, caller, size); !slices.Equal(got, want) {
				t.Errorf("%d to a page, the groups are\n%v\nwant\n%v", size, got, want)
			}
		}
	}
	if n := s.recorded(t).events; n != 0 {
		t.Errorf("creating and renaming groups left %d events", n)
	}
}

func TestEveryGroupHasANameOfItsOwn(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	s.createGroup(t, "équipe")
	other := s.createGroup(t, "staff")
	for _, path := range []string{"/api/groups", groupPath(other) + "/rename"} {
		for _, name := range []string{"équipe", "équipe"} {
			_ = s.nameGroup(t, s.owner, path, name).Problem(t, http.StatusConflict)
		}
		for _, name := range []string{"", " ", "a\nb", strings.Repeat("a", 256)} {
			_ = s.nameGroup(t, s.owner, path, name).Problem(t, http.StatusBadRequest)
		}
	}
	s.createGroup(t, strings.Repeat("\U0001F600", 255))
	if got := s.allGroups(t, s.owner, 10); len(got) != 3 {
		t.Errorf("the groups are %v, want the three created", got)
	}
}

func TestOnlyAnOwnerOfTheRootAdministersGroups(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	root, member := directoryResource(blobfs.RootID), userSubject(newID())
	editor, keeper, ada := newID(), newID(), newID()
	s.grant(t, access.Touch, root, "editor", userSubject(editor))
	s.grant(t, access.Touch, s.resource("/projects"), "owner", userSubject(keeper))
	group, admins := s.createGroup(t, "staff"), s.createGroup(t, "admins")

	attempt := func(t *testing.T, caller, on string, want int) {
		t.Helper()
		for _, response := range []*webtest.Response{
			s.nameGroup(t, caller, groupPath(on)+"/rename", "renamed"),
			s.as(t, caller, groupPath(on)+"/members"),
			s.add(t, caller, on, member),
			s.remove(t, caller, on, member),
			s.add(t, caller, on, sharing.Group(admins)),
			s.remove(t, caller, on, sharing.Group(admins)),
		} {
			_ = response.Problem(t, want)
		}
	}
	before := s.allGroups(t, s.owner, 10)
	for name, caller := range map[string]string{
		"the root's editor": editor, "the root's viewer": s.viewer, "a directory's owner": keeper, "a stranger": s.stranger,
	} {
		t.Run(name, func(t *testing.T) {
			_ = s.nameGroup(t, caller, "/api/groups", "another").Problem(t, http.StatusForbidden)
			attempt(t, caller, group, http.StatusForbidden)
			attempt(t, caller, newID(), http.StatusForbidden)
		})
	}
	t.Run("the root's owner on a missing group", func(t *testing.T) { attempt(t, s.owner, newID(), http.StatusNotFound) })
	if got := s.allGroups(t, s.owner, 10); !slices.Equal(got, before) {
		t.Errorf("after the refusals the groups are %v, want %v", got, before)
	}
	if log, events := s.logOf(t, sharing.GroupResource(group)), s.recorded(t).events; len(log) != 0 || events != 0 {
		t.Errorf("the refusals left the entries %v and %d events", log, events)
	}

	_ = s.nameGroup(t, ada, "/api/groups", "another").Problem(t, http.StatusForbidden)
	s.grantRole(t, s.owner, s.paths["/"], sharing.Group(admins), "owner").Expect(t, http.StatusNoContent)
	s.add(t, s.owner, admins, userSubject(ada)).Expect(t, http.StatusNoContent)
	s.nameGroup(t, ada, "/api/groups", "another").Expect(t, http.StatusCreated)
	s.add(t, ada, group, member).Expect(t, http.StatusNoContent)
	s.remove(t, ada, admins, userSubject(ada)).Expect(t, http.StatusNoContent)
	_ = s.add(t, ada, admins, userSubject(ada)).Problem(t, http.StatusForbidden)
}

func TestAGroupNeverCountsAsTheRootsOwner(t *testing.T) {
	t.Parallel()
	s, known := serveTreeWithOwnRoot(t)
	root, olivia, ada := s.paths["/"], userSubject(s.owner), userSubject(newID())
	group := s.createGroup(t, "admins")
	known.add(group)
	s.grantRole(t, s.owner, root, sharing.Group(group), "owner").Expect(t, http.StatusNoContent)
	s.add(t, s.owner, group, ada).Expect(t, http.StatusNoContent)
	for _, caller := range []string{s.owner, ada.ID} {
		expectLastOwner(t, s.revoke(t, caller, root, olivia))
	}
}

func TestTheServiceChangesNoMembershipWhenItCannotCheck(t *testing.T) {
	t.Parallel()
	s, spice := serveTreeThroughForwarder(t)
	group, member := s.createGroup(t, "staff"), userSubject(newID())
	spice.Sever()
	for _, response := range []*webtest.Response{
		s.add(t, s.owner, group, member), s.remove(t, s.owner, group, member),
		s.nameGroup(t, s.owner, "/api/groups", "another"), s.as(t, s.owner, groupPath(group)+"/members"),
	} {
		if p := response.Problem(t, http.StatusServiceUnavailable); p.Type != web.ProblemTypeBlank || p.Extras["id"] != nil {
			t.Errorf("%+v, want a problem of no type that names no group", p)
		}
	}
	if log, events := s.logOf(t, sharing.GroupResource(group)), s.eventsAbout(t, group); len(log) != 0 || events != 0 {
		t.Errorf("the entries %v and %d events, want none", log, events)
	}
	if got := s.allGroups(t, s.stranger, 10); len(got) != 1 {
		t.Errorf("with SpiceDB out of reach the groups are %v, want the one", got)
	}
}

func TestTheServicesRelayAppliesAMembershipSpiceDBMissed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		operation     string
		nested        bool
		before, after []string
		opens         int
	}{
		{"add", false, nil, []string{"member"}, http.StatusOK},
		{"remove", false, []string{"member"}, nil, http.StatusNotFound},
		{"add", true, nil, []string{"member"}, http.StatusOK},
		{"remove", true, []string{"member"}, nil, http.StatusNotFound},
	} {
		t.Run(fmt.Sprintf("%s, of a group %v", c.operation, c.nested), func(t *testing.T) {
			t.Parallel()
			s, spice := serveTreeThroughForwarder(t)
			group, nora := s.createGroup(t, "staff"), userSubject(newID())
			staff, member := sharing.GroupResource(group), nora
			if c.nested {
				member = sharing.Group(s.createGroup(t, "engineering"))
				s.grant(t, access.Touch, sharing.GroupResource(member.ID), "member", nora)
			}
			s.grant(t, access.Touch, s.resource("/payroll"), "viewer", sharing.Group(group))
			for _, relation := range c.before {
				s.grant(t, access.Touch, staff, relation, member)
			}
			p := s.sendAsSpiceDBFailsHolding(t, spice, "spike_group", group, c.operation, func(requests running) *webtest.Response {
				return requests.changeMember(t, s.owner, group, c.operation, member)
			})
			if p.Type != items.NotAppliedType || p.Extras["id"] != group {
				t.Errorf("%+v, want %s about %s", p, items.NotAppliedType, group)
			}
			if log, events := s.logOf(t, staff), s.eventsAbout(t, group); len(log) != 1 || events != 1 {
				t.Errorf("the entries %v and %d events, want one of each", log, events)
			}
			expectRoles(t, staff, member, c.before...)

			spice.Restore(t)
			processtest.WaitFor(t, "the relay to apply the "+c.operation, func() bool { return s.unpublishedEvents(t) == 0 })
			expectRoles(t, staff, member, c.after...)
			processtest.WaitFor(t, "a check to be answered once SpiceDB is back", func() bool {
				return s.as(t, nora.ID, s.paths["/payroll"]).Status == c.opens
			})
		})
	}
}

func TestTheRelayTakesBackAnAddThatLandsAfterItsRemoval(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		nested bool
		pass   func(s *subject)
		left   []string
	}{
		{"a user's, with the relay", false, func(s *subject) { s.expectPass(s.applier(provider)) }, nil},
		{"a user's, without it", false, func(*subject) {}, []string{"member"}},
		{"a group's, with the relay", true, func(s *subject) { s.expectPass(s.applier(provider)) }, nil},
		{"a group's, without it", true, func(*subject) {}, []string{"member"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, member := newSubject(t), userSubject(newID())
			ensure := func(name string) string {
				group, err := s.known.Ensure(t.Context(), name)
				if err != nil {
					t.Fatal(err)
				}
				return group.ID
			}
			staff := sharing.GroupResource(ensure("staff"))
			if c.nested {
				member = sharing.Group(ensure("engineering"))
			}
			change := func(a applier, role sharing.Role) error {
				_, err := s.service(a).ChangeMember(t.Context(), sharing.Entry{On: staff, Holder: member, Role: role, By: "integration"})
				return err
			}
			writer := lateWriter{provider, make(chan access.Write, 1)}
			err := change(s.applierWith(writer, accesspg.Options{Timeout: 100 * time.Millisecond}), sharing.RoleMember)
			if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("add: %v, want changes.ErrNotApplied for its deadline", err)
			}
			timedOut := receive(t, "timed-out add", writer.late)
			if err := change(s.applier(provider), sharing.NoRole); err != nil {
				t.Fatalf("remove: %v", err)
			}
			expectRoles(t, staff, member)
			if _, err := provider.Write(t.Context(), timedOut); err != nil {
				t.Fatalf("land the timed-out add: %v", err)
			}
			expectRoles(t, staff, member, "member")
			c.pass(s)
			expectRoles(t, staff, member, c.left...)
		})
	}
}

type unheldGroups struct{ changes.Groups }

func (g unheldGroups) Hold(ctx context.Context, session sqlate.Session, id string) error {
	_, err := g.Find(ctx, session, id)
	return err
}

func TestAGroupsDeleteWaitsForAChangeThatNamesItToCommit(t *testing.T) {
	t.Parallel()
	for _, change := range []struct {
		name  string
		keyed bool
		send  func(t *testing.T, s *servedTree, requests running, group string) *webtest.Response
	}{
		{"a grant to it", false, func(t *testing.T, s *servedTree, requests running, group string) *webtest.Response {
			return requests.grantRole(t, s.owner, s.paths["/projects"], sharing.Group(group), "viewer")
		}},
		{"an add to it", false, func(t *testing.T, s *servedTree, requests running, group string) *webtest.Response {
			return requests.add(t, s.owner, group, userSubject(s.stranger))
		}},
		{"an add of a group to it", true, func(t *testing.T, s *servedTree, requests running, group string) *webtest.Response {
			return requests.add(t, s.owner, group, sharing.Group(s.createGroup(t, "inner")))
		}},
		{"an add of it to a group", true, func(t *testing.T, s *servedTree, requests running, group string) *webtest.Response {
			return requests.add(t, s.owner, s.createGroup(t, "outer"), sharing.Group(group))
		}},
	} {
		for _, held := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, held %v", change.name, held), func(t *testing.T) {
				t.Parallel()
				holds := make(chan func() error, 1)
				s := serveTree(t, heldAtCommit(holds), changesWith(func(_ *tree.Service, d *changes.Dependencies) {
					if !held {
						d.Groups = unheldGroups{d.Groups}
					}
				}, changes.Options{}))
				group, committing := s.createGroup(t, "staff"), newGate(t)
				holds <- committing.hold
				answered := s.concurrently(func(requests running) *webtest.Response { return change.send(t, s, requests, group) })
				receive(t, "recorded change", committing.arrived)
				deleted := make(chan error, 1)
				go func() {
					_, err := s.pool.ExecContext(t.Context(), "DELETE FROM spike_group WHERE id = $1", group)
					deleted <- err
				}()
				processtest.WaitFor(t, "the delete to finish or wait for the change", func() bool {
					return len(deleted) > 0 || lockAwaited(t.Context(), t, s.pool)
				})
				if waited := len(deleted) == 0; waited != (held || change.keyed) {
					t.Errorf("the delete waited: %v, want %v", waited, held || change.keyed)
				}
				committing.release()
				_ = receive(t, "answer to the change", answered)
				if err := receive(t, "delete", deleted); err != nil {
					t.Errorf("the group wasn't deleted: %v", err)
				}
			})
		}
	}
}

func TestAChangeThatNamesAGroupWaitsForItsDeleteAndIsRefused(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	outer := s.createGroup(t, "outer")
	for name, c := range map[string]struct {
		on   access.Resource
		send func(requests running, group string) *webtest.Response
	}{
		"a grant to it": {s.resource("/projects"), func(requests running, group string) *webtest.Response {
			return requests.grantRole(t, s.owner, s.paths["/projects"], sharing.Group(group), "viewer")
		}},
		"an add of it to a group": {sharing.GroupResource(outer), func(requests running, group string) *webtest.Response {
			return requests.add(t, s.owner, outer, sharing.Group(group))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			group := s.createGroup(t, name)
			deleting, err := s.pool.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = deleting.Rollback() }()
			if _, err := deleting.ExecContext(t.Context(), "DELETE FROM spike_group WHERE id = $1", group); err != nil {
				t.Fatal(err)
			}
			answered := s.concurrently(func(requests running) *webtest.Response { return c.send(requests, group) })
			processtest.WaitFor(t, "the change to wait for the delete", func() bool { return lockAwaited(t.Context(), t, s.pool) })
			if err := deleting.Commit(); err != nil {
				t.Fatal(err)
			}
			if p := receive(t, "answer to the change", answered).Problem(t, http.StatusNotFound); p.Detail != noGroupDetail {
				t.Errorf("refused as %q, want %q", p.Detail, noGroupDetail)
			}
			if log, events := s.logOf(t, c.on), s.recorded(t).events; len(log) != 0 || events != 0 {
				t.Errorf("the refusal left the entries %v and %d events", log, events)
			}
		})
	}
}

func TestEnsureRecordsAGroupAndANestingOnce(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	first, err := s.known.Ensure(t.Context(), "staff")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.known.Ensure(t.Context(), "staff")
	if err != nil || again != first {
		t.Errorf("ensured %+v, %v, want %+v", again, err, first)
	}
	other, err := s.known.Ensure(t.Context(), "sales")
	if err != nil || other.ID == first.ID {
		t.Errorf("ensured %+v, %v, want a group of its own", other, err)
	}
	for range 2 {
		if err := s.known.EnsureNested(t.Context(), first.ID, other.ID); err != nil {
			t.Fatal(err)
		}
	}
	if nested, err := s.known.Nested(t.Context(), s.records.DB(), first.ID, other.ID); err != nil || !nested {
		t.Errorf("after it is ensured, the group is nested: %v, %v", nested, err)
	}
	if err := s.known.EnsureNested(t.Context(), other.ID, first.ID); !errors.Is(err, groups.ErrCycle) {
		t.Errorf("the reverse: %v, want groups.ErrCycle", err)
	}
	if err := s.known.EnsureNested(t.Context(), first.ID, newID()); !errors.Is(err, groups.ErrNotFound) {
		t.Errorf("a group that isn't recorded: %v, want groups.ErrNotFound", err)
	}
}
