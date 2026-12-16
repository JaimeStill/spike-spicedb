//go:build integration

package integration_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const lastOwnerDetail = "the root directory must keep an owner who is a user, in a grant of their own"

func holderOf(subject access.Subject) map[string]any {
	return map[string]any{"kind": subject.Type, "id": subject.ID}
}

func (s running) grantRole(t *testing.T, caller, item string, holder access.Subject, role string) *webtest.Response {
	t.Helper()
	return s.Post(t, item+"/grant", map[string]any{"holder": holderOf(holder), "role": role}, calledBy(caller))
}

func (s running) revoke(t *testing.T, caller, item string, holder access.Subject) *webtest.Response {
	t.Helper()
	return s.Post(t, item+"/revoke", map[string]any{"holder": holderOf(holder)}, calledBy(caller))
}

func rolesOf(t *testing.T, item access.Resource, holder access.Subject) []string {
	t.Helper()
	stream, err := client.ReadRelationships(t.Context(), &v1.ReadRelationshipsRequest{
		Consistency: &v1.Consistency{Requirement: &v1.Consistency_FullyConsistent{FullyConsistent: true}},
		RelationshipFilter: &v1.RelationshipFilter{ResourceType: item.Type, OptionalResourceId: item.ID,
			OptionalSubjectFilter: &v1.SubjectFilter{SubjectType: holder.Type, OptionalSubjectId: holder.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	roles := []string{}
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			slices.Sort(roles)
			return roles
		}
		if err != nil {
			t.Fatal(err)
		}
		roles = append(roles, response.Relationship.Relation)
	}
}

func expectRoles(t *testing.T, item access.Resource, holder access.Subject, want ...string) {
	t.Helper()
	if got := rolesOf(t, item, holder); !slices.Equal(got, want) {
		t.Errorf("%s %s has the roles %v on the %s, want %v", holder.Type, holder.ID, got, item.Type, want)
	}
}

type logEntry struct {
	holderType, holderID, role, by string
}

func (s *servedTree) logOf(t *testing.T, item access.Resource) []logEntry {
	t.Helper()
	rows, err := s.pool.QueryContext(t.Context(), `SELECT holder_type, holder_id, COALESCE(role, 'revoked'), changed_by
		FROM spike_access_log WHERE item_type = $1 AND item_id = $2
		AND changed_at BETWEEN now() - interval '1 hour' AND now() ORDER BY seq`, item.Type, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var entries []logEntry
	for rows.Next() {
		var e logEntry
		if err := rows.Scan(&e.holderType, &e.holderID, &e.role, &e.by); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return entries
}

func (s *servedTree) resource(path string) access.Resource {
	if strings.HasPrefix(s.paths[path], "/api/files/") {
		return access.Resource{Type: aFile.name, ID: s.id(path)}
	}
	return directoryResource(s.id(path))
}

func objectOf(item access.Resource) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: item.Type, ObjectId: item.ID}
}

func TestTheServiceGrantsOneRoleAndRevokesIt(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	for _, path := range []string{"/projects", "/projects/roadmap.md", "/payroll", "/"} {
		t.Run(path, func(t *testing.T) {
			item, holder := s.resource(path), userSubject(newID())
			who := party{"the holder", user(holder.ID)}
			var log []logEntry
			for _, role := range []string{"viewer", "owner", "editor", "editor", "revoked", "revoked", "viewer"} {
				var held []string
				opens := http.StatusNotFound
				if role == "revoked" {
					s.revoke(t, s.owner, s.paths[path], holder).Expect(t, http.StatusNoContent)
				} else {
					s.grantRole(t, s.owner, s.paths[path], holder, role).Expect(t, http.StatusNoContent)
					held, opens = []string{role}, http.StatusOK
				}
				expectRoles(t, item, holder, held...)
				s.as(t, holder.ID, s.paths[path]).Expect(t, opens)
				freshness := now(t)
				for _, permission := range []string{"view", "edit", "manage"} {
					expect(t, freshness, who, permission, when(slices.Contains(grants[role], permission)), objectOf(item))
				}
				log = append(log, logEntry{"user", holder.ID, role, s.owner})
				if got := s.logOf(t, item); !slices.Equal(got, log) {
					t.Errorf("the log holds\n%v\nwant\n%v", got, log)
				}
				if n := s.eventsAbout(t, item.ID); n != len(log) {
					t.Errorf("after %d changes, %d events", len(log), n)
				}
			}
		})
	}
}

func TestAnOwnerAboveARestrictedDirectoryGrantsItselfAccess(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	payroll, self := s.resource("/payroll"), userSubject(s.owner)
	beneath := []string{"/payroll", "/payroll/salaries.md", "/payroll/payslips/december.md"}
	expectOpens := func(status int) {
		t.Helper()
		for _, path := range beneath {
			s.as(t, s.owner, s.paths[path]).Expect(t, status)
		}
	}
	expectOpens(http.StatusForbidden)
	s.grantRole(t, s.owner, s.paths["/payroll"], self, "viewer").Expect(t, http.StatusNoContent)
	expectOpens(http.StatusOK)
	own := listedGrant{Holder: listedReference{"user", s.owner}, Role: "viewer", On: listedReference{"directory", payroll.ID}}
	if got := s.accessTo(t, s.owner, "/payroll", 1_000); !slices.Contains(got, own) {
		t.Errorf("the access list lacks %+v: %+v", own, got)
	}
	s.revoke(t, s.owner, s.paths["/payroll"], self).Expect(t, http.StatusNoContent)
	expectOpens(http.StatusForbidden)
	want := []logEntry{{"user", s.owner, "viewer", s.owner}, {"user", s.owner, "revoked", s.owner}}
	if got := s.logOf(t, payroll); !slices.Equal(got, want) {
		t.Errorf("the log holds %v, want %v", got, want)
	}
}

func TestAnImportedGrantStaysUntilItIsChanged(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	for _, path := range []string{"/projects", "/projects/roadmap.md"} {
		t.Run(path, func(t *testing.T) {
			item, staff, member := s.resource(path), sharing.Group(newID()), newID()
			imported, other := userSubject(newID()), userSubject(newID())
			s.grant(t, access.Touch, access.Resource{Type: "group", ID: staff.ID}, "member", userSubject(member))
			for _, holder := range []access.Subject{imported, staff} {
				s.grant(t, access.Touch, item, "viewer", holder)
				s.grant(t, access.Touch, item, "editor", holder)
			}
			s.grantRole(t, s.owner, s.paths[path], other, "owner").Expect(t, http.StatusNoContent)
			s.revoke(t, s.owner, s.paths[path], other).Expect(t, http.StatusNoContent)
			if item.Type == aDirectory.name {
				s.change(t, s.owner, path, "unrestrict").Expect(t, http.StatusNoContent)
			}
			processtest.WaitFor(t, "the relay to apply every change again", func() bool { return s.unpublishedEvents(t) == 0 })
			expectRoles(t, item, imported, "editor", "viewer")
			expectRoles(t, item, staff, "editor", "viewer")
			s.as(t, member, s.paths[path]).Expect(t, http.StatusOK)

			s.grantRole(t, s.owner, s.paths[path], imported, "owner").Expect(t, http.StatusNoContent)
			expectRoles(t, item, imported, "owner")
			expectRoles(t, item, staff, "editor", "viewer")
			s.revoke(t, s.owner, s.paths[path], staff).Expect(t, http.StatusNoContent)
			expectRoles(t, item, staff)
			s.as(t, member, s.paths[path]).Expect(t, http.StatusNotFound)
		})
	}
}

func TestTheServiceRefusesToChangeAGrant(t *testing.T) {
	t.Parallel()
	const forbidden, missing = http.StatusForbidden, http.StatusNotFound
	s := serveTree(t)
	editor := newID()
	s.grant(t, access.Touch, directoryResource(blobfs.RootID), "editor", userSubject(editor))
	s.paths["a missing directory"], s.paths["a missing file"] = aDirectory.path(newID()), aFile.path(newID())
	closing := s.addDirectory(t, "a directory being deleted", "closing", directoryResource(blobfs.RootID), false)
	leaving := s.mustCreate(t, s.owner, s.paths["/projects"], aFile, "leaving.md")
	s.paths["a file being deleted"] = aFile.path(leaving)
	for id, k := range map[string]kind{closing.ID: aDirectory, leaving: aFile} {
		if err := marking.on(t.Context(), s.records, k, id); err != nil {
			t.Fatal(err)
		}
	}
	before, holder := s.recorded(t).events, userSubject(newID())
	for _, c := range []struct {
		name, caller, path string
		want               int
	}{
		{"the root's viewer", s.viewer, "/projects", forbidden},
		{"the root's editor", editor, "/projects/roadmap.md", forbidden},
		{"the root's editor", editor, "/", forbidden},
		{"the root's editor", editor, "/payroll", missing},
		{"the restricted directory's viewer", s.insider, "/payroll", forbidden},
		{"the restricted directory's viewer", s.insider, "/payroll/salaries.md", forbidden},
		{"the restricted directory's viewer", s.insider, "/projects", missing},
		{"one file's viewer", s.fileReader, "/payroll/salaries.md", forbidden},
		{"a stranger", s.stranger, "/projects/roadmap.md", missing},
		{"the root's owner", s.owner, "a missing directory", missing},
		{"the root's owner", s.owner, "a missing file", missing},
		{"the root's owner", s.owner, "a directory being deleted", missing},
		{"the root's owner", s.owner, "a file being deleted", missing},
	} {
		t.Run(c.name+" on "+c.path, func(t *testing.T) {
			_ = s.grantRole(t, c.caller, s.paths[c.path], holder, "viewer").Problem(t, c.want)
			_ = s.revoke(t, c.caller, s.paths[c.path], holder).Problem(t, c.want)
			expectRoles(t, s.resource(c.path), holder)
			if log := s.logOf(t, s.resource(c.path)); len(log) != 0 {
				t.Errorf("the refusals left the entries %v", log)
			}
		})
	}
	t.Run("a grant to a group that doesn't exist", func(t *testing.T) {
		missingGroup := sharing.Group(newID())
		for _, path := range []string{"/projects", "/projects/roadmap.md", "/"} {
			if p := s.grantRole(t, s.owner, s.paths[path], missingGroup, "viewer").Problem(t, missing); p.Detail != noGroupDetail {
				t.Errorf("refused on %s as %q, want %q", path, p.Detail, noGroupDetail)
			}
			expectRoles(t, s.resource(path), missingGroup)
			if log := s.logOf(t, s.resource(path)); len(log) != 0 {
				t.Errorf("the refusal on %s left the entries %v", path, log)
			}
		}
	})
	if events := s.recorded(t).events; events != before {
		t.Errorf("the refusals left %d events", events-before)
	}
}

func TestEveryHolderIDTheServiceTakesIsApplied(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	projects := s.resource("/projects")
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	ids := []string{letters + "/_|-=+", strings.Repeat("/", 1024), strings.Repeat("Z", 1024)}
	for _, special := range "/_|-=+" {
		ids = append(ids, string(special))
	}
	for _, id := range ids {
		holder := userSubject(id)
		s.grantRole(t, s.owner, s.paths["/projects"], holder, "viewer").Expect(t, http.StatusNoContent)
		expectRoles(t, projects, holder, "viewer")
		s.revoke(t, s.owner, s.paths["/projects"], holder).Expect(t, http.StatusNoContent)
		expectRoles(t, projects, holder)
	}
	for _, id := range []string{"*", "", "a b", "a:b", "a#b", "é", strings.Repeat("a", 1025)} {
		_ = s.grantRole(t, s.owner, s.paths["/projects"], userSubject(id), "viewer").Problem(t, http.StatusBadRequest)
		_ = s.revoke(t, s.owner, s.paths["/projects"], userSubject(id)).Problem(t, http.StatusBadRequest)
	}
	if n := s.eventsAbout(t, projects.ID); n != 2*len(ids) {
		t.Errorf("%d events, want %d, two for each id taken", n, 2*len(ids))
	}
}

func TestNoDecisionAndNoListReadsTheAccessLogOrTheNestedGroups(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	holder := userSubject(newID())
	s.grantRole(t, s.owner, s.paths["/projects"], holder, "viewer").Expect(t, http.StatusNoContent)
	staff := s.createGroup(t, "staff")
	s.add(t, s.owner, staff, holder).Expect(t, http.StatusNoContent)
	engineering, inner := s.createGroup(t, "engineering"), userSubject(newID())
	s.add(t, s.owner, engineering, inner).Expect(t, http.StatusNoContent)
	s.nest(t, staff, engineering)
	s.grantRole(t, s.owner, s.paths["/projects"], sharing.Group(staff), "viewer").Expect(t, http.StatusNoContent)
	processtest.WaitFor(t, "the relay to apply each change again", func() bool { return s.unpublishedEvents(t) == 0 })
	for _, table := range []string{"spike_access_log", "spike_nested_group"} {
		if _, err := s.pool.ExecContext(t.Context(), "ALTER TABLE "+table+" RENAME TO "+table+"_away"); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/projects", "/projects/roadmap.md"} {
		s.as(t, holder.ID, s.paths[path]).Expect(t, http.StatusOK)
		s.as(t, inner.ID, s.paths[path]).Expect(t, http.StatusOK)
		s.as(t, s.stranger, s.paths[path]).Expect(t, http.StatusNotFound)
		s.as(t, s.owner, s.paths[path]+"/access").Expect(t, http.StatusOK)
	}
	for _, list := range []string{s.paths["/projects"] + "/entries", "/api/shared", "/api/search", "/api/groups"} {
		s.as(t, holder.ID, list).Expect(t, http.StatusOK)
	}
	s.as(t, s.owner, groupPath(staff)+"/members").Expect(t, http.StatusOK)
	s.change(t, s.owner, "/projects", "restrict").Expect(t, http.StatusNoContent)
	_ = s.grantRole(t, s.owner, s.paths["/projects"], holder, "editor").Problem(t, http.StatusInternalServerError)
	_ = s.remove(t, s.owner, staff, holder).Problem(t, http.StatusInternalServerError)
	_ = s.remove(t, s.owner, staff, sharing.Group(engineering)).Problem(t, http.StatusInternalServerError)
}

func TestTheServiceRefusesAGrantOnAnItemThatChangedSinceItsCheck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		substitutes []func(*service.App)
		status      int
		recorded    int
	}{
		{"guarded", nil, http.StatusConflict, 0},
		{"without the guard", []func(*service.App){withoutTheGuard}, http.StatusNoContent, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			between := make(chan func(), 1)
			s := serveTree(t, append(slices.Clone(c.substitutes), interruptedBy(between))...)
			for _, k := range kinds {
				for _, e := range []edit{renaming, moving, marking} {
					t.Run("a "+k.name+" "+e.name, func(t *testing.T) {
						id := s.mustCreate(t, s.owner, s.paths["/projects"], k, k.name+" "+e.name)
						item, holder := access.Resource{Type: k.name, ID: id}, userSubject(newID())
						between <- func() {
							if err := e.on(t.Context(), s.records, k, id); err != nil {
								t.Errorf("the %s wasn't %s: %v", k.name, e.name, err)
							}
						}
						s.grantRole(t, s.owner, k.path(id), holder, "viewer").Expect(t, c.status)
						if len(between) != 0 {
							t.Fatalf("the %s never changed between the check and the commit", k.name)
						}
						if got := len(s.logOf(t, item)); got != c.recorded {
							t.Errorf("the log holds %d entries, want %d", got, c.recorded)
						}
						if got := s.eventsAbout(t, id) - 1; got != c.recorded {
							t.Errorf("the grant left %d events, want %d", got, c.recorded)
						}
						if got := len(rolesOf(t, item, holder)); got != c.recorded {
							t.Errorf("SpiceDB holds %d roles, want %d", got, c.recorded)
						}
					})
				}
			}
		})
	}
}

func TestAnEditOfAFileWaitsForAGrantOnItToCommit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		over  func(*tree.Service) changes.Tree
		waits bool
	}{
		{"held", func(records *tree.Service) changes.Tree { return records }, true},
		{"compared without the lock", func(records *tree.Service) changes.Tree { return comparing{records} }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			holds := make(chan func() error, 1)
			s := serveTree(t, changesOver(c.over, changes.Options{}), heldAtCommit(holds))
			committing, holder := newGate(t), userSubject(newID())
			holds <- committing.hold
			granted := s.concurrently(func(requests running) *webtest.Response {
				return requests.grantRole(t, s.owner, s.paths["/projects/roadmap.md"], holder, "viewer")
			})
			receive(t, "recorded grant", committing.arrived)
			edited := make(chan error, 1)
			go func() { edited <- marking.on(t.Context(), s.records, aFile, s.id("/projects/roadmap.md")) }()
			processtest.WaitFor(t, "the edit to finish or wait for the grant", func() bool {
				return len(edited) > 0 || lockAwaited(t.Context(), t, s.pool)
			})
			if waited := len(edited) == 0; waited != c.waits {
				t.Errorf("the edit waited: %v, want %v", waited, c.waits)
			}
			committing.release()
			receive(t, "answer to the grant", granted).Expect(t, http.StatusNoContent)
			if err := receive(t, "edit", edited); err != nil {
				t.Errorf("the file wasn't marked: %v", err)
			}
		})
	}
}

type roster struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (r *roster) add(ids ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ids == nil {
		r.ids = map[string]bool{}
	}
	for _, id := range ids {
		r.ids[id] = true
	}
}

func (r *roster) lists(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ids[id]
}

type ownRoot struct {
	access.RelationshipReader
	known *roster
}

func (r ownRoot) ReadRelationships(ctx context.Context, freshness access.Freshness, inspection access.Inspection) (access.RelationshipPage, error) {
	page, err := r.RelationshipReader.ReadRelationships(ctx, freshness, inspection)
	if inspection.Resource.ID == blobfs.RootID {
		page.Relationships = slices.DeleteFunc(page.Relationships, func(held access.Relationship) bool { return !r.known.lists(held.Subject.ID) })
	}
	return page, err
}

func serveTreeWithOwnRoot(t *testing.T, substitutes ...func(*service.App)) (*servedTree, *roster) {
	t.Helper()
	known := &roster{}
	s := serveTree(t, append(slices.Clone(substitutes), func(a *service.App) {
		n := a.Nodes()
		a.Graph().Replace(n.Inspector, func(scope *graph.Scope) (*access.Inspector, error) {
			return access.NewInspector(ownRoot{scope.Use(n.AccessProvider), known}), nil
		})
	})...)
	known.add(s.owner)
	return s, known
}

func expectLastOwner(t *testing.T, response *webtest.Response) {
	t.Helper()
	if p := response.Problem(t, http.StatusConflict); p.Detail != lastOwnerDetail {
		t.Errorf("refused as %q, want %q", p.Detail, lastOwnerDetail)
	}
}

func TestTheRootKeepsItsLastOwner(t *testing.T) {
	t.Parallel()
	s, known := serveTreeWithOwnRoot(t)
	root, rootPath := directoryResource(blobfs.RootID), s.paths["/"]
	admins, olivia, omar := sharing.Group(newID()), userSubject(s.owner), userSubject(newID())
	known.add(admins.ID, omar.ID)
	s.grant(t, access.Touch, root, "owner", admins)

	expectLastOwner(t, s.revoke(t, s.owner, rootPath, olivia))
	for _, role := range []string{"viewer", "editor"} {
		expectLastOwner(t, s.grantRole(t, s.owner, rootPath, olivia, role))
	}
	if log, events := s.logOf(t, root), s.eventsAbout(t, root.ID); len(log) != 0 || events != 0 {
		t.Errorf("the refusals left the entries %v and %d events", log, events)
	}
	expectRoles(t, root, olivia, "owner")

	s.grantRole(t, s.owner, rootPath, olivia, "owner").Expect(t, http.StatusNoContent)
	s.grantRole(t, s.owner, rootPath, omar, "viewer").Expect(t, http.StatusNoContent)
	expectLastOwner(t, s.revoke(t, s.owner, rootPath, olivia))
	s.grantRole(t, s.owner, rootPath, omar, "owner").Expect(t, http.StatusNoContent)
	s.grantRole(t, s.owner, rootPath, olivia, "editor").Expect(t, http.StatusNoContent)
	expectRoles(t, root, olivia, "editor")
	expectLastOwner(t, s.revoke(t, omar.ID, rootPath, omar))
	s.revoke(t, omar.ID, rootPath, admins).Expect(t, http.StatusNoContent)
	expectRoles(t, root, admins)

	elsewhere := s.paths["/projects"]
	s.grantRole(t, omar.ID, elsewhere, olivia, "owner").Expect(t, http.StatusNoContent)
	s.revoke(t, omar.ID, elsewhere, olivia).Expect(t, http.StatusNoContent)
}

func TestAnOwnersRemovalCountsOnceItIsRecorded(t *testing.T) {
	t.Parallel()
	var down atomic.Bool
	s, known := serveTreeWithOwnRoot(t, func(a *service.App) {
		n := a.Nodes()
		a.Graph().Replace(n.Relationships, func(scope *graph.Scope) (*access.Relationships, error) {
			return access.NewRelationships(hookedWriter{scope.Use(n.AccessProvider), func() error {
				if down.Load() {
					return errors.New("SpiceDB takes no write")
				}
				return nil
			}}), nil
		})
	})
	root, rootPath := directoryResource(blobfs.RootID), s.paths["/"]
	olivia, omar, oscar := userSubject(s.owner), userSubject(newID()), userSubject(newID())
	known.add(omar.ID, oscar.ID)
	s.grantRole(t, s.owner, rootPath, omar, "owner").Expect(t, http.StatusNoContent)

	down.Store(true)
	for _, unapplied := range []*webtest.Response{
		s.revoke(t, s.owner, rootPath, omar), s.grantRole(t, s.owner, rootPath, oscar, "owner"),
	} {
		if p := unapplied.Problem(t, http.StatusServiceUnavailable); p.Type != items.NotAppliedType || p.Extras["id"] != root.ID {
			t.Errorf("%+v, want %s about the root", p, items.NotAppliedType)
		}
	}
	expectRoles(t, root, omar, "owner")
	expectRoles(t, root, oscar)
	expectLastOwner(t, s.revoke(t, s.owner, rootPath, olivia))

	down.Store(false)
	processtest.WaitFor(t, "the relay to apply both changes", func() bool { return s.unpublishedEvents(t) == 0 })
	expectRoles(t, root, omar)
	expectRoles(t, root, oscar, "owner")
	s.revoke(t, oscar.ID, rootPath, olivia).Expect(t, http.StatusNoContent)
}

type unlockedOwners struct{ changes.Grants }

func (unlockedOwners) LockOwners(context.Context, *sqlate.Tx) error { return nil }

func TestTwoRacingRemovalsNeverTakeTheRootsLastOwner(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		locked bool
		left   int
	}{{"locked", true, 1}, {"without the lock", false, 0}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			holds := make(chan func() error, 1)
			s, known := serveTreeWithOwnRoot(t, heldAtCommit(holds), changesWith(func(_ *tree.Service, d *changes.Dependencies) {
				if !c.locked {
					d.Grants = unlockedOwners{d.Grants}
				}
			}, changes.Options{}))
			root, rootPath := directoryResource(blobfs.RootID), s.paths["/"]
			olivia, omar := userSubject(s.owner), userSubject(newID())
			known.add(omar.ID)
			s.grant(t, access.Touch, root, "owner", omar)

			committing := newGate(t)
			holds <- committing.hold
			first := s.concurrently(func(requests running) *webtest.Response { return requests.revoke(t, s.owner, rootPath, omar) })
			receive(t, "first removal before its commit", committing.arrived)
			second := s.concurrently(func(requests running) *webtest.Response { return requests.revoke(t, omar.ID, rootPath, olivia) })
			processtest.WaitFor(t, "the second removal to finish or wait for the first", func() bool {
				return len(second) > 0 || lockAwaited(t.Context(), t, s.pool)
			})
			if waited := len(second) == 0; waited != c.locked {
				t.Errorf("the second removal waited: %v, want %v", waited, c.locked)
			}
			committing.release()

			receive(t, "answer to the first removal", first).Expect(t, http.StatusNoContent)
			if answer := receive(t, "answer to the second removal", second); c.locked {
				expectLastOwner(t, answer)
			} else {
				answer.Expect(t, http.StatusNoContent)
			}
			if left := len(rolesOf(t, root, olivia)) + len(rolesOf(t, root, omar)); left != c.left {
				t.Errorf("the root keeps %d of its owners, want %d", left, c.left)
			}
		})
	}
}

func TestTheServiceChangesNoGrantWhenItCannotCheck(t *testing.T) {
	t.Parallel()
	s, spice := serveTreeThroughForwarder(t)
	spice.Sever()
	for _, path := range []string{"/projects", "/projects/roadmap.md"} {
		for _, response := range []*webtest.Response{
			s.grantRole(t, s.owner, s.paths[path], userSubject(s.stranger), "viewer"), s.revoke(t, s.owner, s.paths[path], userSubject(s.stranger)),
		} {
			if p := response.Problem(t, http.StatusServiceUnavailable); p.Type != web.ProblemTypeBlank || p.Extras["id"] != nil {
				t.Errorf("%s: %+v, want a problem of no type that names no item", path, p)
			}
		}
		if log, events := s.logOf(t, s.resource(path)), s.eventsAbout(t, s.id(path)); len(log) != 0 || events != 0 {
			t.Errorf("%s: the entries %v and %d events, want none", path, log, events)
		}
	}
}

func TestTheServicesRelayAppliesAGrantAndARevokeSpiceDBMissed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		send          func(t *testing.T, s *servedTree, requests running, holder access.Subject) *webtest.Response
		before, after []string
		opens         int
	}{
		{"a grant in place of another role", func(t *testing.T, s *servedTree, requests running, holder access.Subject) *webtest.Response {
			return requests.grantRole(t, s.owner, s.paths["/payroll"], holder, "editor")
		}, []string{"viewer"}, []string{"editor"}, http.StatusOK},
		{"a first grant", func(t *testing.T, s *servedTree, requests running, holder access.Subject) *webtest.Response {
			return requests.grantRole(t, s.owner, s.paths["/payroll"], holder, "viewer")
		}, nil, []string{"viewer"}, http.StatusOK},
		{"a revoke", func(t *testing.T, s *servedTree, requests running, holder access.Subject) *webtest.Response {
			return requests.revoke(t, s.owner, s.paths["/payroll"], holder)
		}, []string{"viewer"}, nil, http.StatusNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, spice := serveTreeThroughForwarder(t)
			payroll, holder := s.resource("/payroll"), userSubject(newID())
			for _, role := range c.before {
				s.grant(t, access.Touch, payroll, role, holder)
			}
			p := s.sendAsSpiceDBFails(t, spice, "/payroll", c.name, func(requests running) *webtest.Response {
				return c.send(t, s, requests, holder)
			})
			if p.Type != items.NotAppliedType || p.Extras["id"] != payroll.ID {
				t.Errorf("%+v, want %s about %s", p, items.NotAppliedType, payroll.ID)
			}
			if log, events := s.logOf(t, payroll), s.eventsAbout(t, payroll.ID); len(log) != 1 || events != 1 {
				t.Errorf("the entries %v and %d events, want one of each", log, events)
			}
			expectRoles(t, payroll, holder, c.before...)

			spice.Restore(t)
			processtest.WaitFor(t, "the relay to apply "+c.name, func() bool { return s.unpublishedEvents(t) == 0 })
			expectRoles(t, payroll, holder, c.after...)
			processtest.WaitFor(t, "a check to be answered once SpiceDB is back", func() bool {
				return s.as(t, holder.ID, s.paths["/payroll"]).Status == c.opens
			})
		})
	}
}

func (s *subject) changeGrant(service *changes.Service, holder access.Subject, role sharing.Role) (string, error) {
	return service.ChangeGrant(s.t.Context(), sharing.Entry{On: s.item(), Holder: holder, Role: role, By: "integration"}, firstVersion)
}

func (s *subject) startGrant(service *changes.Service, holder access.Subject, role sharing.Role) <-chan result {
	done := make(chan result, 1)
	go func() {
		token, err := s.changeGrant(service, holder, role)
		done <- result{token, err}
	}()
	return done
}

func (s *subject) recordedGrant(operation access.Operation, holder access.Subject) access.Write {
	return access.Write{Updates: []access.Update{{
		Operation: operation, Relationship: access.Relationship{Resource: s.item(), Relation: "viewer", Subject: holder},
	}}}
}

func TestAStalledGrantNeverOutlivesALaterRevoke(t *testing.T) {
	t.Parallel()
	for _, at := range []struct {
		name  string
		stall func(s *subject, build func(access.Writer) applier, hold func() error) *changes.Service
	}{
		{"before its commit", func(s *subject, build func(access.Writer) applier, hold func() error) *changes.Service {
			return s.serviceHolding(build(provider), hold)
		}},
		{"after its commit", func(s *subject, build func(access.Writer) applier, hold func() error) *changes.Service {
			return s.service(hookedApplier{build(provider), hold})
		}},
		{"in its SpiceDB write", func(s *subject, build func(access.Writer) applier, hold func() error) *changes.Service {
			return s.service(build(hookedWriter{provider, hold}))
		}},
	} {
		for _, c := range []struct {
			name       string
			fromRecord bool
			left       []string
		}{{"from the record", true, nil}, {"as recorded", false, []string{"viewer"}}} {
			t.Run(at.name+", "+c.name, func(t *testing.T) {
				t.Parallel()
				s, holder := newSubject(t), userSubject(newID())
				build := func(operation access.Operation) func(access.Writer) applier {
					return func(writer access.Writer) applier {
						if c.fromRecord {
							return s.applier(writer)
						}
						return resent{writer, s.recordedGrant(operation, holder)}
					}
				}
				stalled := newGate(t)
				granted := s.startGrant(at.stall(s, build(access.Touch), stalled.hold), holder, sharing.RoleViewer)
				receive(t, "stalled grant", stalled.arrived)
				revoked := s.startGrant(s.service(build(access.Delete)(provider)), holder, sharing.NoRole)
				s.awaitDoneOrWaiting(revoked)
				stalled.release()
				for name, done := range map[string]<-chan result{"grant": granted, "revoke": revoked} {
					if got := receive(t, name, done); got.err != nil {
						t.Fatalf("%s: %v", name, got.err)
					}
				}
				expectRoles(t, s.item(), holder, c.left...)
				if c.fromRecord {
					s.expectPass(s.applier(provider))
					expectRoles(t, s.item(), holder)
				}
			})
		}
	}
}

func TestTheRelayTakesBackAGrantThatLandsAfterItsRevoke(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		pass func(s *subject)
		left []string
	}{
		{"with the relay", func(s *subject) { s.expectPass(s.applier(provider)) }, nil},
		{"without it", func(*subject) {}, []string{"viewer"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, holder := newSubject(t), userSubject(newID())
			writer := lateWriter{provider, make(chan access.Write, 1)}
			_, err := s.changeGrant(s.service(s.applierWith(writer, accesspg.Options{Timeout: 100 * time.Millisecond})), holder, sharing.RoleViewer)
			if !errors.Is(err, changes.ErrNotApplied) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("grant: %v, want changes.ErrNotApplied for its deadline", err)
			}
			timedOut := receive(t, "timed-out grant", writer.late)
			if _, err := s.changeGrant(s.service(s.applier(provider)), holder, sharing.NoRole); err != nil {
				t.Fatalf("revoke: %v", err)
			}
			expectRoles(t, s.item(), holder)
			if _, err := provider.Write(t.Context(), timedOut); err != nil {
				t.Fatalf("land the timed-out grant: %v", err)
			}
			expectRoles(t, s.item(), holder, "viewer")
			c.pass(s)
			expectRoles(t, s.item(), holder, c.left...)
		})
	}
}

func TestAChangeWritesNoGrantButItsOwnHolders(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	var taken []access.Write
	service := s.service(s.applier(capturingWriter{provider, &taken}))
	for range 3 {
		holder := userSubject(newID())
		for _, role := range []sharing.Role{sharing.RoleViewer, sharing.RoleOwner, sharing.NoRole, sharing.RoleEditor} {
			taken = nil
			if _, err := s.changeGrant(service, holder, role); err != nil {
				t.Fatal(err)
			}
			if len(taken) != 1 || len(taken[0].Updates) != 3 {
				t.Fatalf("a change to a grant made the writes %+v, want one of three updates", taken)
			}
			for _, u := range taken[0].Updates {
				if u.Relationship.Subject != holder || u.Relationship.Resource != s.item() {
					t.Errorf("the change wrote %+v, want its own holder's alone", u.Relationship)
				}
			}
		}
	}
	taken = nil
	if err := restricting.on(s, s.applier(capturingWriter{provider, &taken})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Move(t.Context(), s.item(), firstVersion, blobfs.RootID, firstVersion); err != nil {
		t.Fatal(err)
	}
	if len(taken) != 2 {
		t.Fatalf("a restrict and a move made the writes %+v, want two", taken)
	}
	for _, write := range taken {
		for _, u := range write.Updates {
			if !strings.HasSuffix(u.Relationship.Relation, "parent") {
				t.Errorf("a restrict or a move wrote %+v, want links alone", u.Relationship)
			}
		}
	}
}

func TestAGrantThatCannotRecordItsEventLeavesNoEntry(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	refusal := errors.New("the outbox takes nothing")
	service := s.serviceHolding(s.applier(provider), func() error { return refusal })
	if _, err := s.changeGrant(service, userSubject(newID()), sharing.RoleViewer); !errors.Is(err, refusal) {
		t.Fatalf("grant: %v, want %v", err, refusal)
	}
	var entries int
	if err := s.pool.QueryRowContext(t.Context(), "SELECT count(*) FROM spike_access_log").Scan(&entries); err != nil {
		t.Fatal(err)
	}
	if entries != 0 {
		t.Errorf("the log holds %d entries, want none", entries)
	}
	s.expectEvents()
}
