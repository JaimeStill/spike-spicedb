//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/sweeper"
)

const (
	groupAge      = 5 * time.Second
	importedGroup = "legacy/team"
)

func (s running) deleteGroup(t *testing.T, caller, doomed string) *webtest.Response {
	t.Helper()
	return s.Delete(t, groupPath(doomed), calledBy(caller))
}

func cleanupsDue(t *testing.T, pool *sql.DB) int {
	t.Helper()
	var n int
	if err := pool.QueryRowContext(t.Context(), "SELECT count(*) FROM spike_deleted_group").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func ageGroups(t *testing.T, pool *sql.DB) {
	t.Helper()
	if _, err := pool.ExecContext(t.Context(), "UPDATE spike_deleted_group SET deleted_at = now() - interval '6 seconds'"); err != nil {
		t.Fatal(err)
	}
}

func TestTheServiceDeletesAGroupWithEverythingThatNamesIt(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	began := time.Now()
	staff, inner, outer, other := s.createGroup(t, "staff"), s.createGroup(t, "inner"), s.createGroup(t, "outer"), s.createGroup(t, "other")
	member, beneath, imported, kept := newID(), newID(), newID(), newID()
	s.add(t, s.owner, staff, userSubject(member)).Expect(t, http.StatusNoContent)
	s.add(t, s.owner, inner, userSubject(beneath)).Expect(t, http.StatusNoContent)
	s.add(t, s.owner, other, userSubject(kept)).Expect(t, http.StatusNoContent)
	s.nest(t, staff, inner)
	s.nest(t, outer, staff)
	s.grantRole(t, s.owner, s.paths["/projects"], sharing.Group(staff), "viewer").Expect(t, http.StatusNoContent)
	s.grantRole(t, s.owner, s.paths["/projects"], sharing.Group(other), "viewer").Expect(t, http.StatusNoContent)
	s.grantRole(t, s.owner, s.paths["/payroll/salaries.md"], sharing.Group(staff), "editor").Expect(t, http.StatusNoContent)
	s.grantRole(t, s.owner, s.paths["/payroll"], sharing.Group(outer), "viewer").Expect(t, http.StatusNoContent)
	s.grant(t, access.Touch, sharing.GroupResource(staff), "member", userSubject(imported))
	s.grant(t, access.Touch, sharing.GroupResource(staff), "member", sharing.Group(importedGroup+staff))
	s.grant(t, access.Touch, sharing.GroupResource(importedGroup+outer), "member", sharing.Group(staff))
	s.grant(t, access.Touch, s.resource("/projects/roadmap.md"), "owner", sharing.Group(staff))

	opens := func(status int) {
		t.Helper()
		for _, caller := range []string{member, beneath, imported} {
			for _, path := range []string{"/projects", "/projects/roadmap.md", "/payroll", "/payroll/salaries.md"} {
				s.as(t, caller, s.paths[path]).Expect(t, status)
			}
		}
		s.as(t, kept, s.paths["/projects"]).Expect(t, http.StatusOK)
	}
	opens(http.StatusOK)
	logged := []access.Resource{sharing.GroupResource(staff), sharing.GroupResource(outer), s.resource("/projects"), s.resource("/payroll/salaries.md")}
	var logs [][]logEntry
	for _, item := range logged {
		logs = append(logs, s.logOf(t, item))
	}
	events := s.recorded(t).events

	expectDeleted(t, s.deleteGroup(t, s.owner, staff))
	expectUnnamed(t, group(staff))
	opens(http.StatusNotFound)
	expectRoles(t, s.resource("/projects"), sharing.Group(other), "viewer")
	expectRoles(t, sharing.GroupResource(inner), userSubject(beneath), "member")
	for outer, inner := range map[string]string{outer: staff, staff: inner} {
		if s.recordsNesting(t, outer, inner) {
			t.Errorf("PostgreSQL still records %s inside %s", inner, outer)
		}
	}
	for name, response := range map[string]*webtest.Response{
		"delete":  s.deleteGroup(t, s.owner, staff),
		"members": s.as(t, s.owner, groupPath(staff)+"/members"),
		"rename":  s.nameGroup(t, s.owner, groupPath(staff)+"/rename", "renamed"),
		"add":     s.add(t, s.owner, staff, userSubject(member)),
		"grant":   s.grantRole(t, s.owner, s.paths["/projects"], sharing.Group(staff), "viewer"),
		"nest":    s.add(t, s.owner, outer, sharing.Group(staff)),
	} {
		if p := response.Problem(t, http.StatusNotFound); p.Detail != noGroupDetail {
			t.Errorf("the %s is refused as %q, want %q", name, p.Detail, noGroupDetail)
		}
	}
	if all := s.allGroups(t, s.stranger, 10); slices.ContainsFunc(all, func(g groups.Group) bool { return g.ID == staff }) || len(all) != 3 {
		t.Errorf("the groups are %v, want the other three", all)
	}
	if again := s.createGroup(t, "staff"); again == staff {
		t.Error("the new group of the name has the deleted one's id")
	}
	opens(http.StatusNotFound)

	processtest.WaitFor(t, "the relay to reach every earlier event", func() bool { return s.unpublishedEvents(t) == 0 })
	processtest.WaitFor(t, "the sweeper to forget the group", func() bool { return cleanupsDue(t, s.pool) == 0 })
	if took := time.Since(began); took >= 30*time.Second {
		t.Errorf("the sweep took %v, so its interval may have started it, not the delete", took)
	}
	expectUnnamed(t, group(staff))
	for i, item := range logged {
		if got := s.logOf(t, item); !slices.Equal(got, logs[i]) {
			t.Errorf("after the delete the log of %v is %v, want %v", item, got, logs[i])
		}
	}
	if got := s.recorded(t).events; got != events {
		t.Errorf("the delete left %d events", got-events)
	}
	if _, err := s.pool.ExecContext(t.Context(), "UPDATE messaging_outbox SET published_at = NULL"); err != nil {
		t.Fatal(err)
	}
	processtest.WaitFor(t, "the relay to apply every event again", func() bool { return s.unpublishedEvents(t) == 0 })
	expectUnnamed(t, group(staff))
	opens(http.StatusNotFound)
}

func TestAGroupsDeleteSpiceDBMissedIsFinishedByTheSweeper(t *testing.T) {
	t.Parallel()
	s, spice := serveTreeThroughForwarder(t)
	doomed, nora := s.createGroup(t, "staff"), newID()
	s.add(t, s.owner, doomed, userSubject(nora)).Expect(t, http.StatusNoContent)
	s.grantRole(t, s.owner, s.paths["/projects"], sharing.Group(doomed), "viewer").Expect(t, http.StatusNoContent)
	before := len(naming(t, group(doomed)))

	p := s.sendAsSpiceDBFailsHolding(t, spice, "spike_group", doomed, "delete", func(requests running) *webtest.Response {
		return requests.deleteGroup(t, s.owner, doomed)
	})
	if p.Type != items.NotAppliedType || p.Extras["id"] != doomed {
		t.Errorf("%+v, want %s about %s", p, items.NotAppliedType, doomed)
	}
	if found := naming(t, group(doomed)); len(found) != before || cleanupsDue(t, s.pool) != 1 {
		t.Errorf("SpiceDB names the group in %v, and %d cleanups are due, want all %d and one", found, cleanupsDue(t, s.pool), before)
	}
	if all := s.allGroups(t, s.stranger, 10); len(all) != 0 {
		t.Errorf("the groups are %v, want none", all)
	}

	spice.Restore(t)
	processtest.WaitFor(t, "the sweeper to finish the delete", func() bool { return cleanupsDue(t, s.pool) == 0 })
	expectUnnamed(t, group(doomed))
	processtest.WaitFor(t, "a check to be answered once SpiceDB is back", func() bool {
		return s.as(t, nora, s.paths["/projects"]).Status == http.StatusNotFound
	})
	_ = s.deleteGroup(t, s.owner, doomed).Problem(t, http.StatusNotFound)
	s.createGroup(t, "staff")
}

func TestAGroupsDeleteNotYetClearedCanLeaveACycleInSpiceDB(t *testing.T) {
	t.Parallel()
	clearings := &recordedClearings{}
	s := serveTree(t, clearings.substitute)
	chain := s.nestedChain(t, 3)
	outer, doomed, inner := chain[0], chain[1], chain[2]
	s.grant(t, access.Touch, s.resource("/projects"), "viewer", sharing.Group(outer))
	clearings.refuse(doomed)
	_ = s.deleteGroup(t, s.owner, doomed).Problem(t, http.StatusServiceUnavailable)
	s.nest(t, inner, outer)
	for _, link := range [][2]string{{outer, doomed}, {doomed, inner}, {inner, outer}} {
		expectRoles(t, sharing.GroupResource(link[0]), sharing.Group(link[1]), "member")
	}
	_ = s.as(t, s.stranger, s.paths["/projects"]).Problem(t, http.StatusServiceUnavailable)

	clearings.refuse("")
	processtest.WaitFor(t, "the sweeper to finish the delete", func() bool { return cleanupsDue(t, s.pool) == 0 })
	expectUnnamed(t, group(doomed))
	s.expectNested(t, inner, outer, true)
	s.as(t, s.stranger, s.paths["/projects"]).Expect(t, http.StatusNotFound)
}

func TestAGroupsDeleteThatCannotBeCheckedDeletesNothing(t *testing.T) {
	t.Parallel()
	s, spice := serveTreeThroughForwarder(t)
	doomed := s.createGroup(t, "staff")
	spice.Sever()
	if p := s.deleteGroup(t, s.owner, doomed).Problem(t, http.StatusServiceUnavailable); p.Extras["id"] != nil {
		t.Errorf("%+v, want a problem that names no group", p)
	}
	if all := s.allGroups(t, s.stranger, 10); len(all) != 1 || cleanupsDue(t, s.pool) != 0 {
		t.Errorf("the groups are %v, with %d cleanups due, want the one and none", all, cleanupsDue(t, s.pool))
	}
}

func (s *subject) group(name string) string {
	s.t.Helper()
	g, err := s.known.Ensure(s.t.Context(), name)
	if err != nil {
		s.t.Fatal(err)
	}
	return g.ID
}

func (s *subject) membership(outer string, member access.Subject, role sharing.Role) sharing.Entry {
	return entryFor(sharing.GroupResource(outer), member, role)
}

func (s *subject) stateOver(known changes.Groups) applier {
	return accesspg.New(s.records.DB(), access.NewRelationships(provider), changes.State(s.records, known, s.grants), accesspg.Options{Timeout: failsafe})
}

func (s *subject) serviceOver(known changes.Groups, applier changes.Applier) *changes.Service {
	d := s.dependencies(s.records, s.recorder, applier)
	d.Groups = known
	return changes.New(d, changes.Options{})
}

func TestAGroupsDeleteWaitsForAnApplyAlreadyWriting(t *testing.T) {
	t.Parallel()
	unheld := func(s *subject, w access.Writer) applier {
		return accesspg.New(s.records.DB(), access.NewRelationships(w), changes.State(s.records, unheldGroups{s.known}, s.grants), accesspg.Options{Timeout: failsafe})
	}
	held := func(s *subject, w access.Writer) applier { return s.applier(w) }
	locked := func(s *subject) changes.Applier { return s.applier(provider) }
	unlocked := func(s *subject) changes.Applier { return unlockedClearer{s.applier(provider)} }
	type change func(s *subject, service *changes.Service, doomed string) error
	grant := change(func(s *subject, service *changes.Service, doomed string) error {
		_, err := service.ChangeGrant(s.t.Context(), entryFor(s.item(), sharing.Group(doomed), "viewer"), firstVersion)
		return err
	})
	add := func(entry func(s *subject, doomed, other string) sharing.Entry) change {
		return func(s *subject, service *changes.Service, doomed string) error {
			_, err := service.ChangeMember(s.t.Context(), entry(s, doomed, s.group("other")))
			return err
		}
	}
	addUser := add(func(s *subject, doomed, _ string) sharing.Entry {
		return s.membership(doomed, userSubject(newID()), "member")
	})
	nestIn := add(func(s *subject, doomed, other string) sharing.Entry {
		return s.membership(doomed, sharing.Group(other), "member")
	})
	nestUnder := add(func(s *subject, doomed, other string) sharing.Entry {
		return s.membership(other, sharing.Group(doomed), "member")
	})
	for _, c := range []struct {
		name     string
		change   change
		applying func(*subject, access.Writer) applier
		clearing func(*subject) changes.Applier
		waits    bool
	}{
		{"a grant to it", grant, held, locked, true},
		{"a grant to it, without holding the group", grant, unheld, locked, false},
		{"an add of it to a group", nestUnder, held, locked, true},
		{"an add of it to a group, without holding the group", nestUnder, unheld, locked, false},
		{"an add to it", addUser, held, locked, true},
		{"an add to it, without the item's lock", addUser, held, unlocked, false},
		{"an add of a group to it", nestIn, held, locked, true},
		{"an add of a group to it, without the item's lock", nestIn, held, unlocked, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			doomed, writing := s.group("staff"), newGate(t)
			changed := make(chan error, 1)
			go func() {
				changed <- c.change(s, s.service(c.applying(s, hookedWriter{provider, writing.hold})), doomed)
			}()
			receive(t, "change in its SpiceDB write", writing.arrived)

			deleted := make(chan error, 1)
			go func() { deleted <- s.service(c.clearing(s)).DeleteGroup(t.Context(), doomed) }()
			s.await("delete finished or waiting for the apply", func(ctx context.Context) bool {
				return len(deleted) > 0 || s.waiting(ctx)
			})
			if waited := len(deleted) == 0; waited != c.waits {
				t.Errorf("the delete waited: %v, want %v", waited, c.waits)
			}
			writing.release()
			if err := receive(t, "answer to the change", changed); err != nil {
				t.Errorf("the change: %v", err)
			}
			if err := receive(t, "answer to the delete", deleted); err != nil {
				t.Errorf("the delete: %v", err)
			}
			if found := naming(t, group(doomed)); (len(found) == 0) != c.waits {
				t.Errorf("SpiceDB names the group in %v, cleared %v, want %v", found, len(found) == 0, c.waits)
			}
		})
	}
}

type heldGroupDelete struct {
	changes.Groups
	hold func() error
}

func (g heldGroupDelete) Delete(ctx context.Context, session sqlate.Session, id string) error {
	if err := g.Groups.Delete(ctx, session, id); err != nil {
		return err
	}
	return g.hold()
}

type rowBeforeLock struct{ heldGroupDelete }

func (rowBeforeLock) LockNesting(context.Context, *sqlate.Tx) error { return nil }

func (g rowBeforeLock) Delete(ctx context.Context, session sqlate.Session, id string) error {
	if err := g.heldGroupDelete.Delete(ctx, session, id); err != nil {
		return err
	}
	return g.Groups.LockNesting(ctx, session.(*sqlate.Tx))
}

func TestAChangeThatMeetsAGroupsDeleteNeverDeadlocks(t *testing.T) {
	t.Parallel()
	type contested struct{ doomed, above, beneath, beside string }
	member := func(outer func(contested) string, inner func(contested) string, role sharing.Role) func(*subject, *changes.Service, contested) error {
		return func(s *subject, service *changes.Service, g contested) error {
			_, err := service.ChangeMember(s.t.Context(), s.membership(outer(g), sharing.Group(inner(g)), role))
			return err
		}
	}
	it, above := func(g contested) string { return g.doomed }, func(g contested) string { return g.above }
	beneath, beside := func(g contested) string { return g.beneath }, func(g contested) string { return g.beside }
	remove := func(which func(contested) string) func(*subject, *changes.Service, contested) error {
		return func(s *subject, service *changes.Service, g contested) error {
			return service.DeleteGroup(s.t.Context(), which(g))
		}
	}
	for _, c := range []struct {
		name     string
		run      func(*subject, *changes.Service, contested) error
		want     error
		deadlock bool
	}{
		{"an add of it to a group", member(beside, it, "member"), groups.ErrNotFound, true},
		{"an add of a group to it", member(it, beside, "member"), groups.ErrNotFound, true},
		{"an add again of the group it is inside", member(above, it, "member"), groups.ErrNotFound, true},
		{"its removal from a group", member(above, it, sharing.NoRole), nil, true},
		{"a removal of a group from it", member(it, beneath, sharing.NoRole), groups.ErrNotFound, true},
		{"a delete of the group it is inside", remove(above), nil, true},
		{"a delete of a group inside it", remove(beneath), nil, true},
		{"another delete of it", remove(it), groups.ErrNotFound, true},
		{"a rename of it", func(s *subject, service *changes.Service, g contested) error {
			return service.RenameGroup(s.t.Context(), g.doomed, "renamed")
		}, groups.ErrNotFound, false},
		{"a rename of another to its name", func(s *subject, service *changes.Service, g contested) error {
			return service.RenameGroup(s.t.Context(), g.above, "contested")
		}, nil, false},
		{"a grant to it", func(s *subject, service *changes.Service, g contested) error {
			_, err := service.ChangeGrant(s.t.Context(), entryFor(s.item(), sharing.Group(g.doomed), "owner"), firstVersion)
			return err
		}, groups.ErrNotFound, false},
		{"a revoke from it", func(s *subject, service *changes.Service, g contested) error {
			_, err := service.ChangeGrant(s.t.Context(), entryFor(s.item(), sharing.Group(g.doomed), sharing.NoRole), firstVersion)
			return err
		}, nil, false},
	} {
		for _, rowFirst := range []bool{false, true} {
			if rowFirst && !c.deadlock {
				continue
			}
			t.Run(fmt.Sprintf("%s, the row before the lock %v", c.name, rowFirst), func(t *testing.T) {
				t.Parallel()
				s := newSubject(t)
				g := contested{s.group("contested"), s.group("above"), s.group("beneath"), s.group("beside")}
				for _, link := range [][2]string{{g.above, g.doomed}, {g.doomed, g.beneath}} {
					if _, err := s.service(s.applier(provider)).ChangeMember(t.Context(), s.membership(link[0], sharing.Group(link[1]), "member")); err != nil {
						t.Fatal(err)
					}
				}
				committing := newGate(t)
				holding := heldGroupDelete{s.known, committing.hold}
				var deleting changes.Groups = holding
				if rowFirst {
					deleting = rowBeforeLock{holding}
				}
				deleted, changed := make(chan error, 1), make(chan error, 1)
				go func() { deleted <- s.serviceOver(deleting, s.applier(provider)).DeleteGroup(t.Context(), g.doomed) }()
				receive(t, "delete before its commit", committing.arrived)
				go func() { changed <- c.run(s, s.service(s.applier(provider)), g) }()
				s.await("change waiting for the delete", s.waiting)
				committing.release()
				atDelete, atChange := receive(t, "answer to the delete", deleted), receive(t, "answer to the change", changed)
				if rowFirst {
					if both := fmt.Sprint(atDelete, atChange); !strings.Contains(both, "deadlock") {
						t.Errorf("the delete and the change answered %v and %v, want PostgreSQL to end one as a deadlock", atDelete, atChange)
					}
					return
				}
				if atDelete != nil || !errors.Is(atChange, c.want) {
					t.Errorf("the delete and the change answered %v and %v, want success and %v", atDelete, atChange, c.want)
				}
				s.expectPass(s.applier(provider))
				expectUnnamed(t, group(g.doomed))
			})
		}
	}
}

type remembering struct{ changes.Groups }

func (g remembering) Find(ctx context.Context, session sqlate.Session, id string) (groups.Group, error) {
	found, err := g.Groups.Find(ctx, session, id)
	if errors.Is(err, groups.ErrNotFound) {
		return groups.Group{ID: id}, nil
	}
	return found, err
}

func (remembering) Hold(context.Context, sqlate.Session, string) error { return nil }

func TestNoEarlierEventRestoresADeletedGroup(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		over    func(changes.Groups) changes.Groups
		returns []string
	}{
		{"from the record", func(known changes.Groups) changes.Groups { return known }, nil},
		{"without seeing that it is gone", func(known changes.Groups) changes.Groups { return remembering{known} }, []string{"member", "owner", "viewer"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			applying := s.stateOver(c.over(s.known))
			service := s.service(applying)
			doomed, outer, inner := s.group("staff"), s.group("outer"), s.group("inner")
			f, _ := s.grantedFile(service, "granted")
			for _, e := range []sharing.Entry{
				s.membership(doomed, userSubject(newID()), "member"),
				s.membership(doomed, sharing.Group(inner), "member"),
				s.membership(outer, sharing.Group(doomed), "member"),
			} {
				if _, err := service.ChangeMember(t.Context(), e); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := service.ChangeGrant(t.Context(), entryFor(s.item(), sharing.Group(doomed), "viewer"), firstVersion); err != nil {
				t.Fatal(err)
			}
			if _, err := service.ChangeGrant(t.Context(), entryFor(access.Resource{Type: aFile.name, ID: f.ObjectId}, sharing.Group(doomed), "owner"), firstFileVersion); err != nil {
				t.Fatal(err)
			}
			write(t, relate(s.above, "editor", members(importedGroup+doomed)))
			s.expectPass(applying)
			if found := naming(t, group(doomed)); len(found) != 5 {
				t.Fatalf("SpiceDB names the group in %v, want five", found)
			}

			if err := service.DeleteGroup(t.Context(), doomed); err != nil {
				t.Fatal(err)
			}
			expectUnnamed(t, group(doomed))
			s.replay()
			s.expectPass(applying)
			var relations []string
			for _, found := range naming(t, group(doomed)) {
				_, relation, _ := strings.Cut(found, "#")
				relation, _, _ = strings.Cut(relation, "@")
				relations = append(relations, relation)
			}
			if slices.Sort(relations); !slices.Equal(relations, c.returns) {
				t.Errorf("the replay restored %v, want %v", relations, c.returns)
			}
			if c.returns != nil {
				return
			}

			ageGroups(t, s.pool)
			s.sweepGroups(s.pool, s.applier(provider), 100, t.Output())
			processtest.WaitFor(t, "the sweeper to forget the group", func() bool { return cleanupsDue(t, s.pool) == 0 })
			s.replay()
			s.expectPass(applying)
			expectUnnamed(t, group(doomed))
			if found := naming(t, group(importedGroup+doomed)); len(found) != 1 {
				t.Errorf("SpiceDB names a group PostgreSQL never recorded in %v, want its grant", found)
			}
		})
	}
}

func (s *subject) sweepGroups(pool *sql.DB, clearer sweeper.Clearer, batch int, log io.Writer) *sweeper.Sweeper {
	s.t.Helper()
	w, err := sweeper.NewGroups(sweeper.GroupDependencies{
		Pool: pool, Groups: s.known, Clearer: clearer, Logger: slog.New(slog.NewTextHandler(log, nil)),
	}, sweeper.Policy{Interval: time.Hour, Batch: batch, Age: groupAge, Shutdown: failsafe})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := w.Start(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		if err := w.Shutdown(context.Background()); err != nil {
			s.t.Errorf("stop the sweeper: %v", err)
		}
	})
	return w
}

func (s *subject) deletedGroups(n int) []*v1.ObjectReference {
	s.t.Helper()
	granting, deleting := s.service(s.applier(provider)), s.service(s.applier(clearingWriter{provider, refusingToClear}))
	deleted := make([]*v1.ObjectReference, n)
	for i := range deleted {
		id := s.group(fmt.Sprintf("deleted %d", i))
		if _, err := granting.ChangeGrant(s.t.Context(), entryFor(s.item(), sharing.Group(id), "viewer"), firstVersion); err != nil {
			s.t.Fatal(err)
		}
		if err := deleting.DeleteGroup(s.t.Context(), id); !errors.Is(err, changes.ErrNotApplied) {
			s.t.Fatalf("delete: %v, want ErrNotApplied", err)
		}
		deleted[i] = group(id)
	}
	return deleted
}

func TestAGrantThatLandsAfterItsGroupsDeleteIsRemovedOnceTheDeleteIsOldEnough(t *testing.T) {
	t.Parallel()
	for _, swept := range []bool{true, false} {
		t.Run(fmt.Sprintf("with the sweeper %v", swept), func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			doomed := s.group("staff")
			writer := lateWriter{provider, make(chan access.Write, 1)}
			_, err := s.service(s.applierWith(writer, accesspg.Options{Timeout: 100 * time.Millisecond})).
				ChangeGrant(t.Context(), entryFor(s.item(), sharing.Group(doomed), "viewer"), firstVersion)
			if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("grant: %v, want ErrNotApplied for its deadline", err)
			}
			timedOut := receive(t, "timed-out grant", writer.late)
			if err := s.service(s.applier(provider)).DeleteGroup(t.Context(), doomed); err != nil {
				t.Fatal(err)
			}
			s.expectPass(s.applier(provider))
			expectUnnamed(t, group(doomed))
			if _, err := provider.Write(t.Context(), timedOut); err != nil {
				t.Fatalf("land the timed-out grant: %v", err)
			}
			expectRoles(t, s.item(), sharing.Group(doomed), "viewer")
			if !swept {
				s.expectPass(s.applier(provider))
				expectRoles(t, s.item(), sharing.Group(doomed), "viewer")
				return
			}

			clearer := &countingClearer{Clearer: s.applier(provider), answers: asAnswered}
			s.sweepGroups(s.pool, clearer, 100, t.Output()).Nudge()
			var deletedAt time.Time
			if err := s.pool.QueryRowContext(t.Context(), "SELECT deleted_at FROM spike_deleted_group WHERE group_id = $1", doomed).Scan(&deletedAt); err != nil {
				t.Fatal(err)
			}
			processtest.WaitFor(t, "the sweeper to take the group", func() bool { return clearer.count() > 0 })
			if old := time.Since(deletedAt); old < groupAge {
				t.Errorf("the sweeper took the group %v after its delete, want at least %v", old, groupAge)
			}
			processtest.WaitFor(t, "the sweeper to forget the group", func() bool { return cleanupsDue(t, s.pool) == 0 })
			expectUnnamed(t, group(doomed))
		})
	}
}

func TestAGroupSweepOnAPoolOfTwoGoesPastARefusalAndALaterOneFinishes(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	deleted := s.deletedGroups(5)
	kept := s.group("kept")
	write(t, relate(s.below, "viewer", members(kept)))
	ageGroups(t, s.pool)
	refusals, log := &recordedClearings{}, &serviceLog{}
	refusals.refuse(deleted[2].ObjectId)
	s.pool.SetMaxOpenConns(2)
	w := s.sweepGroups(s.pool, s.applier(clearingWriter{provider, refusals.clear}), 2, log)
	processtest.WaitFor(t, "the first sweep to leave the refused group alone", func() bool { return cleanupsDue(t, s.pool) == 1 })
	for i, doomed := range deleted {
		if found := naming(t, doomed); (len(found) != 0) != (i == 2) {
			t.Errorf("SpiceDB names group %d in %v", i, found)
		}
	}
	processtest.WaitFor(t, "the refusal to be logged", func() bool { return strings.Contains(log.String(), "SpiceDB refuses to clear") })

	refusals.refuse("")
	w.Nudge()
	processtest.WaitFor(t, "the next sweep to finish it", func() bool { return cleanupsDue(t, s.pool) == 0 })
	expectUnnamed(t, deleted...)
	if found := naming(t, group(kept)); len(found) != 1 {
		t.Errorf("a group no one deleted is named in %v, want its grant", found)
	}
}

func TestAGroupSweepEndsWhenSpiceDBStopsAnsweringAndALaterOneFinishes(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	deleted := s.deletedGroups(3)
	ageGroups(t, s.pool)
	cfg, err := settings.Load(task, database.Config{})
	if err != nil {
		t.Fatal(err)
	}
	spice := processtest.Forward(t, cfg.SpiceDBEndpoint)
	through, err := spicedb.New(spice.Addr(), cfg.SpiceDBKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = through.Close() })
	spice.Sever()

	log, clearer := &serviceLog{}, &countingClearer{Clearer: s.applier(through), answers: asAnswered}
	w := s.sweepGroups(s.pool, clearer, 100, log)
	processtest.WaitFor(t, "the pass to be logged", func() bool { return strings.Contains(log.String(), "the pass ended early") })
	if clearer.count() != 1 || cleanupsDue(t, s.pool) != len(deleted) {
		t.Errorf("the pass tried %d groups and left %d, want one and all %d", clearer.count(), cleanupsDue(t, s.pool), len(deleted))
	}
	spice.Restore(t)
	w.Nudge()
	processtest.WaitFor(t, "a later pass to finish every group", func() bool { return cleanupsDue(t, s.pool) == 0 })
	expectUnnamed(t, deleted...)
}
