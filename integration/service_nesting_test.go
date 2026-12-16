//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const (
	cycleDetail = "a group can't be inside itself, directly or through other groups"
	chainDetail = "a chain of nested groups would hold more than 10 groups"
)

func (s *servedTree) nest(t *testing.T, outer, inner string) {
	t.Helper()
	s.add(t, s.owner, outer, sharing.Group(inner)).Expect(t, http.StatusNoContent)
}

func (s *servedTree) nestedChain(t *testing.T, length int) []string {
	t.Helper()
	outermostFirst := []string{s.createGroup(t, newID())}
	for len(outermostFirst) < length {
		inner := s.createGroup(t, newID())
		s.nest(t, outermostFirst[len(outermostFirst)-1], inner)
		outermostFirst = append(outermostFirst, inner)
	}
	return outermostFirst
}

func (s *servedTree) recordsNesting(t *testing.T, outer, inner string) bool {
	t.Helper()
	var nested bool
	if err := s.pool.QueryRowContext(t.Context(),
		"SELECT EXISTS (SELECT 1 FROM spike_nested_group WHERE group_id = $1 AND member_id = $2)", outer, inner).Scan(&nested); err != nil {
		t.Fatal(err)
	}
	return nested
}

func (s *servedTree) expectNested(t *testing.T, outer, inner string, want bool) {
	t.Helper()
	held := len(rolesOf(t, sharing.GroupResource(outer), sharing.Group(inner))) == 1
	if recorded := s.recordsNesting(t, outer, inner); recorded != want || held != want {
		t.Errorf("%s in %s: PostgreSQL records it %v and SpiceDB holds it %v, want %v", inner, outer, recorded, held, want)
	}
}

func (s *servedTree) expectNestingRefused(t *testing.T, outer, inner, detail string) {
	t.Helper()
	events, entries := s.recorded(t).events, len(s.logOf(t, sharing.GroupResource(outer)))
	if p := s.add(t, s.owner, outer, sharing.Group(inner)).Problem(t, http.StatusConflict); p.Detail != detail {
		t.Errorf("refused as %q, want %q", p.Detail, detail)
	}
	s.expectNested(t, outer, inner, false)
	if e, l := s.recorded(t).events, len(s.logOf(t, sharing.GroupResource(outer))); e != events || l != entries {
		t.Errorf("the refusal left %d events and %d entries", e-events, l-entries)
	}
}

func TestAPersonInTheInnermostGroupOpensWhatTheOutermostWasGranted(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	chain, nora := s.nestedChain(t, groupCap), newID()
	s.add(t, s.owner, chain[groupCap-1], userSubject(nora)).Expect(t, http.StatusNoContent)
	for path, role := range map[string]string{"/projects": "viewer", "/payroll/salaries.md": "editor"} {
		s.grantRole(t, s.owner, s.paths[path], sharing.Group(chain[0]), role).Expect(t, http.StatusNoContent)
	}
	opens := func(status int) {
		t.Helper()
		for _, path := range []string{"/projects", "/projects/roadmap.md", "/payroll/salaries.md"} {
			s.as(t, nora, s.paths[path]).Expect(t, status)
		}
	}
	opens(http.StatusOK)

	outer, inner := chain[4], chain[5]
	log := []logEntry{{"group", inner, "member", s.owner}}
	for _, operation := range []string{"remove", "remove", "add", "add", "remove"} {
		s.changeMember(t, s.owner, outer, operation, sharing.Group(inner)).Expect(t, http.StatusNoContent)
		s.expectNested(t, outer, inner, operation == "add")
		if operation == "add" {
			opens(http.StatusOK)
			expectMembers(t, s.membersOf(t, outer, 10), listedReference{"group", inner})
			log = append(log, logEntry{"group", inner, "member", s.owner})
		} else {
			opens(http.StatusNotFound)
			expectMembers(t, s.membersOf(t, outer, 10))
			log = append(log, logEntry{"group", inner, "revoked", s.owner})
		}
		if got := s.logOf(t, sharing.GroupResource(outer)); !slices.Equal(got, log) {
			t.Errorf("the log holds\n%v\nwant\n%v", got, log)
		}
		if n := s.eventsAbout(t, outer); n != len(log) {
			t.Errorf("after %d changes, %d events", len(log), n)
		}
	}
}

func TestTheServiceRefusesAGroupInsideItself(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	chain, shared := s.nestedChain(t, 4), s.createGroup(t, "shared")
	s.nest(t, chain[0], shared)
	s.nest(t, chain[3], shared)
	for name, link := range map[string]struct{ outer, inner string }{
		"itself":                   {chain[1], chain[1]},
		"the group it holds":       {chain[1], chain[0]},
		"one it holds indirectly":  {chain[3], chain[0]},
		"one that holds it by two": {shared, chain[0]},
	} {
		t.Run(name, func(t *testing.T) { s.expectNestingRefused(t, link.outer, link.inner, cycleDetail) })
	}
	s.remove(t, s.owner, chain[1], sharing.Group(chain[2])).Expect(t, http.StatusNoContent)
	s.nest(t, chain[3], chain[1])
}

func TestTheServiceRefusesAnEleventhNestedGroup(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	full, pair := s.nestedChain(t, groupCap), s.nestedChain(t, 2)
	single := s.createGroup(t, "single")
	s.nest(t, full[7], full[9])
	s.nest(t, full[0], full[8])
	for name, link := range map[string]struct{ outer, inner string }{
		"a group above the top":                     {single, full[0]},
		"two groups above the top":                  {pair[1], full[0]},
		"two groups above the second":               {pair[1], full[1]},
		"a group beneath the bottom":                {full[9], single},
		"two groups beneath the bottom":             {full[9], pair[0]},
		"two groups beneath the ninth, also second": {full[8], pair[0]},
	} {
		t.Run(name, func(t *testing.T) { s.expectNestingRefused(t, link.outer, link.inner, chainDetail) })
	}
	t.Run("two chains that join in the middle", func(t *testing.T) {
		upper, lower := s.nestedChain(t, 5), s.nestedChain(t, 6)
		s.expectNestingRefused(t, upper[4], lower[0], chainDetail)
		s.nest(t, upper[4], lower[1])
	})
	t.Run("the links already there are taken again", func(t *testing.T) {
		for _, at := range []int{0, 4, 8} {
			s.nest(t, full[at], full[at+1])
		}
	})
	t.Run("the links that make ten", func(t *testing.T) {
		s.nest(t, pair[1], full[2])
		s.nest(t, full[8], single)
	})
}

func TestAGroupReachedByManyPathsIsCountedOnce(t *testing.T) {
	t.Parallel()
	const levels, wide = groupCap - 1, 12
	s := serveTree(t)
	var above, top []string
	for range levels {
		var level []string
		for range wide {
			id := newID()
			if _, err := s.pool.ExecContext(t.Context(), "INSERT INTO spike_group (id, name) VALUES ($1, $1::uuid::text)", id); err != nil {
				t.Fatal(err)
			}
			for _, outer := range above {
				if _, err := s.pool.ExecContext(t.Context(), "INSERT INTO spike_nested_group (group_id, member_id) VALUES ($1, $2)", outer, id); err != nil {
					t.Fatal(err)
				}
			}
			level = append(level, id)
		}
		if top == nil {
			top = level
		}
		above = level
	}
	tenth, eleventh := s.createGroup(t, "tenth"), s.createGroup(t, "eleventh")
	s.nest(t, above[0], tenth)
	s.expectNestingRefused(t, tenth, eleventh, chainDetail)
	s.expectNestingRefused(t, eleventh, top[0], chainDetail)
	s.expectNestingRefused(t, tenth, top[0], cycleDetail)
}

func TestTheServiceNestsNoGroupItDoesNotKnow(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	staff, missing := s.createGroup(t, "staff"), newID()
	for _, link := range []struct{ outer, inner string }{{staff, missing}, {missing, staff}, {missing, missing}} {
		if p := s.add(t, s.owner, link.outer, sharing.Group(link.inner)).Problem(t, http.StatusNotFound); p.Detail != noGroupDetail {
			t.Errorf("refused as %q, want %q", p.Detail, noGroupDetail)
		}
		if log := s.logOf(t, sharing.GroupResource(link.outer)); len(log) != 0 {
			t.Errorf("the refusal left the entries %v", log)
		}
		expectRoles(t, sharing.GroupResource(link.outer), sharing.Group(link.inner))
	}
	_ = s.remove(t, s.owner, missing, sharing.Group(staff)).Problem(t, http.StatusNotFound)
	if n := s.recorded(t).events; n != 0 {
		t.Errorf("the refusals left %d events", n)
	}
}

func TestAnImportedNestingStaysUntilItIsRemoved(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	staff, known, other := s.createGroup(t, "staff"), s.createGroup(t, "engineering"), s.createGroup(t, "sales")
	inStaff := sharing.GroupResource(staff)
	capitals := "ABCDEF01-9D2E-40A4-8C85-90DC5CC3327A"
	imported := []string{known, newID(), "legacy/team", capitals}
	for _, id := range imported {
		s.grant(t, access.Touch, inStaff, "member", sharing.Group(id))
	}
	s.nest(t, staff, other)
	s.remove(t, s.owner, staff, sharing.Group(other)).Expect(t, http.StatusNoContent)
	processtest.WaitFor(t, "the relay to apply both changes again", func() bool { return s.unpublishedEvents(t) == 0 })
	for _, id := range imported {
		expectRoles(t, inStaff, sharing.Group(id), "member")
		s.remove(t, s.owner, staff, sharing.Group(id)).Expect(t, http.StatusNoContent)
		expectRoles(t, inStaff, sharing.Group(id))
	}
	processtest.WaitFor(t, "the relay to apply every removal again", func() bool { return s.unpublishedEvents(t) == 0 })
}

type unlockedNesting struct{ changes.Groups }

func (unlockedNesting) LockNesting(context.Context, *sqlate.Tx) error { return nil }

func TestRacingChangesToNestedGroupsRunOneAtATime(t *testing.T) {
	t.Parallel()
	type link struct{ outer, inner string }
	for _, c := range []struct {
		name          string
		operation     string
		links         func(t *testing.T, s *servedTree) (first, second link)
		refusal       string
		locked, alone []bool
	}{
		{"two that together pass the cap", "add", func(t *testing.T, s *servedTree) (link, link) {
			upper, middle, lower := s.nestedChain(t, 4), s.nestedChain(t, 4), s.nestedChain(t, 4)
			return link{upper[3], middle[0]}, link{middle[3], lower[0]}
		}, chainDetail, []bool{true, false}, []bool{true, true}},
		{"two that together make a cycle", "add", func(t *testing.T, s *servedTree) (link, link) {
			one, other := s.nestedChain(t, 2), s.nestedChain(t, 2)
			return link{one[1], other[0]}, link{other[1], one[0]}
		}, cycleDetail, []bool{true, false}, []bool{true, true}},
		{"a removal of the link being added", "remove", func(t *testing.T, s *servedTree) (link, link) {
			added := link{s.createGroup(t, newID()), s.createGroup(t, newID())}
			return added, added
		}, "", []bool{false, false}, []bool{true, true}},
	} {
		for _, locked := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, locked %v", c.name, locked), func(t *testing.T) {
				t.Parallel()
				holds := make(chan func() error, 1)
				s := serveTree(t, heldAtCommit(holds), changesWith(func(_ *tree.Service, d *changes.Dependencies) {
					if !locked {
						d.Groups = unlockedNesting{d.Groups}
					}
				}, changes.Options{}))
				one, other := c.links(t, s)
				committing := newGate(t)
				holds <- committing.hold
				first := s.concurrently(func(requests running) *webtest.Response {
					return requests.add(t, s.owner, one.outer, sharing.Group(one.inner))
				})
				receive(t, "first change before its commit", committing.arrived)
				second := s.concurrently(func(requests running) *webtest.Response {
					return requests.changeMember(t, s.owner, other.outer, c.operation, sharing.Group(other.inner))
				})
				processtest.WaitFor(t, "the second change to finish or wait for the first", func() bool {
					return len(second) > 0 || lockAwaited(t.Context(), t, s.pool)
				})
				if waited := len(second) == 0; waited != locked {
					t.Errorf("the second change waited: %v, want %v", waited, locked)
				}
				committing.release()

				receive(t, "answer to the first change", first).Expect(t, http.StatusNoContent)
				answer, want := receive(t, "answer to the second change", second), c.alone
				if locked {
					want = c.locked
				}
				if locked && c.refusal != "" {
					if p := answer.Problem(t, http.StatusConflict); p.Detail != c.refusal {
						t.Errorf("the second is refused as %q, want %q", p.Detail, c.refusal)
					}
				} else {
					answer.Expect(t, http.StatusNoContent)
				}
				s.expectNested(t, one.outer, one.inner, want[0])
				s.expectNested(t, other.outer, other.inner, want[1])
			})
		}
	}
}

type refusingWriter struct {
	access.Writer
	refuses func(access.Resource) bool
}

func (w refusingWriter) Write(ctx context.Context, write access.Write) (string, error) {
	for _, u := range write.Updates {
		if w.refuses(u.Relationship.Resource) {
			return "", errors.New("SpiceDB takes no write about it")
		}
	}
	return w.Writer.Write(ctx, write)
}

func serveTreeWhereARemovalStaysUnapplied(t *testing.T) (s *servedTree, outer, inner string, apply func()) {
	t.Helper()
	var held atomic.Value
	held.Store("")
	s = serveTree(t, func(a *service.App) {
		n := a.Nodes()
		a.Graph().Replace(n.Relationships, func(scope *graph.Scope) (*access.Relationships, error) {
			return access.NewRelationships(refusingWriter{scope.Use(n.AccessProvider), func(item access.Resource) bool {
				return item.ID == held.Load()
			}}), nil
		})
	})
	pair := s.nestedChain(t, 2)
	outer, inner = pair[0], pair[1]
	held.Store(outer)
	if p := s.remove(t, s.owner, outer, sharing.Group(inner)).Problem(t, http.StatusServiceUnavailable); p.Type != items.NotAppliedType || p.Extras["id"] != outer {
		t.Errorf("%+v, want %s about %s", p, items.NotAppliedType, outer)
	}
	if s.recordsNesting(t, outer, inner) {
		t.Error("PostgreSQL still records the nesting that was removed")
	}
	expectRoles(t, sharing.GroupResource(outer), sharing.Group(inner), "member")
	return s, outer, inner, func() {
		t.Helper()
		held.Store("")
		processtest.WaitFor(t, "the relay to apply the removal", func() bool { return s.unpublishedEvents(t) == 0 })
		s.expectNested(t, outer, inner, false)
	}
}

func TestAGroupsRemovalNotYetAppliedCanLeaveACycleInSpiceDB(t *testing.T) {
	t.Parallel()
	s, outer, inner, apply := serveTreeWhereARemovalStaysUnapplied(t)
	ofOuter, ofInner := newID(), newID()
	s.grant(t, access.Touch, sharing.GroupResource(outer), "member", userSubject(ofOuter))
	s.grant(t, access.Touch, sharing.GroupResource(inner), "member", userSubject(ofInner))
	s.grant(t, access.Touch, s.resource("/projects"), "viewer", sharing.Group(outer))
	s.nest(t, inner, outer)
	s.expectNested(t, inner, outer, true)

	_ = s.as(t, s.stranger, s.paths["/projects"]).Problem(t, http.StatusServiceUnavailable)
	s.as(t, s.stranger, s.paths["/payroll"]).Expect(t, http.StatusNotFound)
	for name, member := range map[string]string{"outer": ofOuter, "inner": ofInner} {
		answers := map[int]int{}
		for range trials {
			answers[s.as(t, member, s.paths["/projects"]).Status]++
		}
		t.Logf("a member of the %s group opens what the outer was granted, %d times: the statuses %v", name, trials, answers)
		if answers[http.StatusOK]+answers[http.StatusServiceUnavailable] != trials {
			t.Errorf("a member of the %s group got the statuses %v, want 200 or 503", name, answers)
		}
		for _, list := range []string{"/api/shared", "/api/search"} {
			processtest.WaitFor(t, "a member's list to meet the cycle", func() bool {
				return s.as(t, member, list).Status == http.StatusServiceUnavailable
			})
		}
	}

	apply()
	s.expectNested(t, inner, outer, true)
	s.as(t, s.stranger, s.paths["/projects"]).Expect(t, http.StatusNotFound)
	s.as(t, ofOuter, s.paths["/projects"]).Expect(t, http.StatusOK)
	s.as(t, ofInner, s.paths["/projects"]).Expect(t, http.StatusNotFound)
	for _, member := range []string{ofOuter, ofInner} {
		processtest.WaitFor(t, "a member's list to be answered", func() bool { return s.as(t, member, "/api/shared").Status == http.StatusOK })
	}
}

func TestAGroupsRemovalNotYetAppliedCanLeaveAChainPastTheCapInSpiceDB(t *testing.T) {
	t.Parallel()
	s, outer, inner, apply := serveTreeWhereARemovalStaysUnapplied(t)
	above, beneath, nora := s.nestedChain(t, groupCap-1), s.nestedChain(t, groupCap-1), newID()
	s.nest(t, above[groupCap-2], outer)
	s.nest(t, inner, beneath[0])
	s.grant(t, access.Touch, sharing.GroupResource(beneath[groupCap-2]), "member", userSubject(nora))
	s.grant(t, access.Touch, s.resource("/projects"), "viewer", sharing.Group(above[0]))
	s.as(t, nora, s.paths["/projects"]).Expect(t, http.StatusOK)
	s.as(t, s.stranger, s.paths["/projects"]).Expect(t, http.StatusNotFound)

	apply()
	s.as(t, nora, s.paths["/projects"]).Expect(t, http.StatusNotFound)
}
