//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/sweeper"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

func (s *servedTree) objectAt(path string) *v1.ObjectReference {
	if strings.HasPrefix(s.paths[path], aFile.path("")) {
		return file(s.id(path))
	}
	return directory(s.id(path))
}

func (s *servedTree) objectsAt(paths ...string) []*v1.ObjectReference {
	objects := make([]*v1.ObjectReference, len(paths))
	for i, path := range paths {
		objects[i] = s.objectAt(path)
	}
	return objects
}

func (s *servedTree) addVault(t *testing.T) (keeper string, branch []string) {
	t.Helper()
	keeper = newID()
	for _, added := range []struct {
		path, above, name string
		kind
	}{
		{"/projects/vault", "/projects", "vault", aDirectory},
		{"/projects/vault/keys", "/projects/vault", "keys", aDirectory},
		{"/projects/vault/keys/master.md", "/projects/vault/keys", "master.md", aFile},
		{"/projects/vault/secret.md", "/projects/vault", "secret.md", aFile},
	} {
		s.paths[added.path] = added.kind.path(s.mustCreate(t, s.owner, s.paths[added.above], added.kind, added.name))
	}
	for _, path := range []string{"/projects/vault", "/projects/vault/secret.md"} {
		s.grantRole(t, s.owner, s.paths[path], userSubject(keeper), "owner").Expect(t, http.StatusNoContent)
	}
	s.change(t, s.owner, "/projects/vault", "restrict").Expect(t, http.StatusNoContent)
	return keeper, []string{
		"/projects", "/projects/roadmap.md", "/projects/vault", "/projects/vault/secret.md", "/projects/vault/keys", "/projects/vault/keys/master.md",
	}
}

func (s *servedTree) expectStatus(t *testing.T, want string, items ...*v1.ObjectReference) {
	t.Helper()
	for _, item := range items {
		if got := rowOf(t, s.pool, item); got != want {
			t.Errorf("the %s %s is %q, want %q", item.ObjectType, item.ObjectId, got, want)
		}
	}
}

func (s *servedTree) gone(t *testing.T, items ...*v1.ObjectReference) bool {
	t.Helper()
	return !slices.ContainsFunc(items, func(item *v1.ObjectReference) bool { return rowOf(t, s.pool, item) != "" })
}

type recordedClearings struct {
	mu      sync.Mutex
	order   []string
	refused string
}

func (r *recordedClearings) clear(item access.Resource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.order = append(r.order, item.ID)
	if item.ID == r.refused {
		return refusingToClear(item)
	}
	return nil
}

func (r *recordedClearings) refuse(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refused = id
}

func (r *recordedClearings) tried() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.order)
}

func (r *recordedClearings) substitute(a *service.App) {
	substituteWriter(func(w access.Writer) access.Writer { return clearingWriter{w, r.clear} })(a)
}

func TestTheServiceDeletesADirectoryAndEverythingInIt(t *testing.T) {
	t.Parallel()
	began, clearings := time.Now(), &recordedClearings{}
	s := serveTree(t, clearings.substitute)
	keeper, paths := s.addVault(t)
	branch, top := s.objectsAt(paths...), s.id("/projects")
	s.as(t, s.owner, s.paths["/projects/vault"]).Expect(t, http.StatusForbidden)
	s.as(t, keeper, s.paths["/projects/vault/keys/master.md"]).Expect(t, http.StatusOK)
	other := s.mustCreate(t, s.owner, s.paths["/"], aDirectory, "other")
	log, events := s.logOf(t, directoryResource(s.id("/projects/vault"))), s.recorded(t).events

	clearings.refuse(top)
	expectDeleted(t, s.delete(t, s.owner, s.paths["/projects"], firstVersion))
	for _, path := range paths {
		for _, caller := range []string{s.owner, s.viewer, keeper} {
			_ = s.as(t, caller, s.paths[path]).Problem(t, http.StatusNotFound)
		}
	}
	processtest.WaitFor(t, "the sweep to remove all the directory holds", func() bool { return s.gone(t, branch[1:]...) })
	expectUnnamed(t, branch[1:]...)
	processtest.WaitFor(t, "the sweep to be refused the directory itself", func() bool { return slices.Contains(clearings.tried(), top) })
	s.expectStatus(t, string(blobfs.StatusDeleting), branch[0])
	_ = s.create(t, s.owner, s.paths["/"], aDirectory, "projects").Problem(t, http.StatusConflict)
	order := clearings.tried()
	for beneath, above := range map[string]string{
		"/projects/vault/keys/master.md": "/projects/vault/keys", "/projects/vault/keys": "/projects/vault",
		"/projects/vault/secret.md": "/projects/vault", "/projects/vault": "/projects", "/projects/roadmap.md": "/projects",
	} {
		if first, then := slices.Index(order, s.id(beneath)), slices.Index(order, s.id(above)); first < 0 || first > then {
			t.Errorf("%s was cleared at %d and %s, which holds it, at %d", beneath, first, above, then)
		}
	}

	clearings.refuse("")
	expectDeleted(t, s.delete(t, s.owner, aDirectory.path(other), firstVersion))
	processtest.WaitFor(t, "the next delete's sweep to finish both", func() bool { return s.gone(t, branch[0], directory(other)) })
	if took := time.Since(began); took >= 30*time.Second {
		t.Errorf("the sweeps took %v, so their interval may have started them, not the deletes", took)
	}
	expectUnnamed(t, branch[0], directory(other))
	s.mustCreate(t, s.owner, s.paths["/"], aDirectory, "projects")
	if got := s.logOf(t, directoryResource(s.id("/projects/vault"))); !slices.Equal(got, log) || s.recorded(t).events != events+1 {
		t.Errorf("the deletes left the log as %v, with %d events, want %v and %d", got, s.recorded(t).events-1, log, events)
	}
}

func TestARefusedDirectoryDeleteRecordsNothing(t *testing.T) {
	t.Parallel()
	const bad, forbidden, missing, mismatch = http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusPreconditionFailed
	s := serveTree(t)
	editor := newID()
	s.grant(t, access.Touch, s.resource("/projects"), "editor", userSubject(editor))
	s.paths["a missing directory"] = aDirectory.path(newID())
	s.addDirectory(t, "a directory being deleted", "closing", directoryResource(blobfs.RootID), false)
	if _, err := s.pool.ExecContext(t.Context(), "UPDATE blobfs_directory SET status = 'deleting' WHERE id = $1", s.id("a directory being deleted")); err != nil {
		t.Fatal(err)
	}
	before, relations := s.recorded(t), relationsOf(t, s.objectAt("/projects"))
	for _, c := range []struct {
		name, caller, path string
		version            int64
		want               int
	}{
		{"the root's owner", s.owner, "/", firstVersion, bad},
		{"the root's viewer", s.viewer, "/", firstVersion, forbidden},
		{"a stranger", s.stranger, "/", firstVersion, missing},
		{"the root's viewer", s.viewer, "/projects", firstVersion, forbidden},
		{"an editor", editor, "/projects", firstVersion, forbidden},
		{"a stranger", s.stranger, "/projects", firstVersion, missing},
		{"a stranger, at another version", s.stranger, "/projects", 9, missing},
		{"the root's viewer", s.viewer, "/payroll", firstVersion, missing},
		{"the restricted directory's viewer", s.insider, "/payroll", firstVersion, forbidden},
		{"the restricted directory's viewer, at another version", s.insider, "/payroll", 9, forbidden},
		{"the root's owner, at another version", s.owner, "/projects", 9, mismatch},
		{"the root's owner, who can't open it, at another version", s.owner, "/payroll", 9, mismatch},
		{"the root's owner", s.owner, "a missing directory", firstVersion, missing},
		{"the root's owner", s.owner, "a directory being deleted", firstVersion, missing},
	} {
		t.Run(fmt.Sprintf("%s deletes %s", c.name, c.path), func(t *testing.T) {
			_ = s.delete(t, c.caller, s.paths[c.path], c.version).Problem(t, c.want)
		})
	}
	_ = s.Delete(t, s.paths["/projects"], calledBy(s.owner)).Problem(t, http.StatusPreconditionRequired)
	s.expectRecorded(t, before)
	expectRelations(t, s.objectAt("/projects"), relations)
	expectDeleted(t, s.delete(t, s.owner, s.paths["/payroll"], firstVersion))
}

func TestADeletedDirectoryIsGoneFromEveryListBeforeItsSweep(t *testing.T) {
	t.Parallel()
	s := serveTree(t, refusingToClearAnything)
	keeper, paths := s.addVault(t)
	branch := s.objectsAt(paths...)
	entry := func(path, kind string, nameOnly bool) map[string]any {
		return s.entry(path, path[strings.LastIndex(path, "/")+1:], kind, nameOnly)
	}
	root, payroll := s.entry("/", "/", "directory", false), entry("/payroll", "directory", true)
	projects, vault := entry("/projects", "directory", false), entry("/projects/vault", "directory", false)
	roadmap, secret := entry("/projects/roadmap.md", "file", false), entry("/projects/vault/secret.md", "file", false)
	keys, master := entry("/projects/vault/keys", "directory", false), entry("/projects/vault/keys/master.md", "file", false)
	lists := []struct {
		caller, path  string
		before, after []map[string]any
	}{
		{s.owner, s.paths["/"] + "/entries", []map[string]any{payroll, projects}, []map[string]any{payroll}},
		{keeper, "/api/shared", []map[string]any{secret, vault}, nil},
		{keeper, "/api/search", []map[string]any{keys, master, secret, vault}, nil},
		{s.viewer, "/api/search", []map[string]any{root, projects, roadmap}, []map[string]any{root}},
		{s.owner, "/api/search?q=vault", []map[string]any{entry("/projects/vault", "directory", true)}, nil},
	}
	for _, l := range lists {
		expectPage(t, s, l.caller, l.path, l.before...)
	}

	expectDeleted(t, s.delete(t, s.owner, s.paths["/projects"], firstVersion))
	processtest.WaitFor(t, "the sweep to be refused", func() bool { return strings.Contains(s.log.String(), "SpiceDB refuses to clear") })
	s.expectStatus(t, string(blobfs.StatusDeleting), branch...)
	for _, item := range branch {
		if len(naming(t, item)) == 0 {
			t.Errorf("SpiceDB doesn't name the %s %s, want nothing cleaned yet", item.ObjectType, item.ObjectId)
		}
	}
	for _, l := range lists {
		expectPage(t, s, l.caller, l.path, l.after...)
	}
	for _, path := range paths {
		target, version := s.paths[path], firstVersion+1
		answers := map[string]*webtest.Response{"open": s.as(t, keeper, target)}
		if s.objectAt(path).ObjectType == aFile.name {
			version = firstFileVersion + 1
		} else {
			answers["page"] = s.as(t, keeper, target+"/entries")
			answers["restrict"] = s.post(t, s.owner, target+"/restrict")
			answers["unrestrict"] = s.post(t, s.owner, target+"/unrestrict")
			answers["create"] = s.create(t, s.owner, target, aFile, "late")
			answers["move into it"] = s.move(t, s.owner, s.paths["/payroll"], firstVersion, s.id(path))
		}
		answers["access list"] = s.as(t, s.owner, target+"/access")
		answers["rename"] = s.rename(t, s.owner, target, version, "renamed")
		answers["move"] = s.move(t, s.owner, target, version, blobfs.RootID)
		answers["grant"] = s.grantRole(t, s.owner, target, userSubject(newID()), "viewer")
		answers["revoke"] = s.revoke(t, s.owner, target, userSubject(keeper))
		answers["delete"] = s.delete(t, s.owner, target, version)
		for operation, answer := range answers {
			if answer.Status != http.StatusNotFound {
				t.Errorf("%s on %s: %d, want 404", operation, path, answer.Status)
			}
		}
	}
	_ = s.create(t, s.owner, s.paths["/"], aDirectory, "projects").Problem(t, http.StatusConflict)
}

func (s *servedTree) deleteDirectoryNow(t *testing.T, id string) {
	if _, err := sqlate.Transact(t.Context(), s.records.DB(), func(tx *sqlate.Tx) (struct{}, error) {
		return struct{}{}, s.records.DeleteDirectory(t.Context(), tx, id, firstVersion)
	}, nil); err != nil {
		t.Errorf("the directory wasn't deleted: %v", err)
	}
}

func TestAChangeBeneathADirectoryDeletedSinceItsCheckIsRefused(t *testing.T) {
	t.Parallel()
	const missing, conflict, mismatch = http.StatusNotFound, http.StatusConflict, http.StatusPreconditionFailed
	between := make(chan func(), 1)
	s := serveTree(t, interruptedBy(between), withoutSweeping)
	for _, k := range kinds {
		for _, c := range []struct {
			name string
			only string
			send func(path string) *webtest.Response
			want int
		}{
			{"rename", "", func(path string) *webtest.Response { return s.rename(t, s.owner, path, k.firstVersion(), "renamed") }, mismatch},
			{"move", "", func(path string) *webtest.Response {
				return s.move(t, s.owner, path, k.firstVersion(), s.id("/projects"))
			}, mismatch},
			{"grant", "", func(path string) *webtest.Response {
				return s.grantRole(t, s.owner, path, userSubject(newID()), "viewer")
			}, conflict},
			{"delete", "", func(path string) *webtest.Response { return s.delete(t, s.owner, path, k.firstVersion()) }, missing},
			{"restrict", aDirectory.name, func(path string) *webtest.Response { return s.post(t, s.owner, path+"/restrict") }, conflict},
			{"create", aDirectory.name, func(path string) *webtest.Response { return s.create(t, s.owner, path, aFile, "late") }, conflict},
		} {
			if c.only != "" && c.only != k.name {
				continue
			}
			t.Run(c.name+" a "+k.name, func(t *testing.T) {
				top := s.mustCreate(t, s.owner, s.paths["/"], aDirectory, "above the "+k.name+" of a "+c.name)
				id := s.mustCreate(t, s.owner, aDirectory.path(top), k, "beneath")
				events := s.recorded(t).events
				between <- func() { s.deleteDirectoryNow(t, top) }
				_ = c.send(k.path(id)).Problem(t, c.want)
				if len(between) != 0 {
					t.Fatal("the directory above was never deleted between the check and the commit")
				}
				s.expectStatus(t, string(blobfs.StatusDeleting), directory(top), k.ref(id))
				if got := s.recorded(t).events; got != events {
					t.Errorf("the refused %s left %d events", c.name, got-events)
				}
			})
		}
	}
}

type idleTree struct{}

func (idleTree) Sweep(context.Context, tree.SweepOptions) (bool, error) { return false, nil }

func withoutSweeping(a *service.App) {
	n := a.Nodes()
	a.Graph().Replace(n.Sweeper, func(s *graph.Scope) (*sweeper.Sweeper, error) {
		return sweeper.New(sweeper.Dependencies{
			Pool: s.Use(n.Database).Conn(), Tree: idleTree{}, Clearer: s.Use(n.Applier), Logger: s.Use(n.Logger),
		}, sweeper.Policy{Interval: time.Hour, Batch: 1, Age: time.Minute, Shutdown: time.Second})
	})
}

type heldDelete struct {
	changes.Tree
	hold func() error
}

func (h heldDelete) DeleteDirectory(ctx context.Context, tx *sqlate.Tx, id string, version int64) error {
	if err := h.Tree.DeleteDirectory(ctx, tx, id, version); err != nil {
		return err
	}
	return h.hold()
}

type unheldUnlocked struct{ unlocked }

func (unheldUnlocked) Hold(context.Context, sqlate.Session, string, int64) error { return nil }

func (s *servedTree) raced(t *testing.T, k kind) (id, parentID, status string) {
	t.Helper()
	parent := map[string]string{aDirectory.name: "parent_id", aFile.name: "directory_id"}[k.name]
	err := s.pool.QueryRowContext(t.Context(), "SELECT id, "+parent+", status FROM blobfs_"+k.name+" WHERE name = 'raced'").Scan(&id, &parentID, &status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return id, parentID, status
}

func TestAnItemEnteringADirectoryAsItIsDeletedIsDeletedOrRefused(t *testing.T) {
	t.Parallel()
	for _, k := range kinds {
		live := map[string]string{aDirectory.name: string(blobfs.DirectoryStatusActive), aFile.name: string(blobfs.StatusAvailable)}[k.name]
		for _, entering := range []string{"create", "move"} {
			for _, deleteFirst := range []bool{false, true} {
				for _, c := range []struct {
					name      string
					over      func(*tree.Service) changes.Tree
					protected bool
				}{
					{"guarded", func(records *tree.Service) changes.Tree { return records }, true},
					{"without its locks", func(records *tree.Service) changes.Tree { return unheldUnlocked{unlocked{records}} }, false},
				} {
					t.Run(fmt.Sprintf("a %s's %s, %s, the delete first %v", k.name, entering, c.name, deleteFirst), func(t *testing.T) {
						t.Parallel()
						stores, pool := createDatabase(t)
						holds, committing := make(chan func() error, 1), newGate(t)
						deleting := func() error { return nil }
						if deleteFirst {
							deleting = committing.hold
						}
						s := plantTree(t, startService(t, stores, withoutSweeping, heldAtCommit(holds),
							changesOver(func(records *tree.Service) changes.Tree { return heldDelete{c.over(records), deleting} }, changes.Options{})), pool)
						doomed := s.mustCreate(t, s.owner, s.paths["/"], aDirectory, "doomed")
						inner := s.mustCreate(t, s.owner, aDirectory.path(doomed), aDirectory, "inner")
						enter, entered := func(requests running) *webtest.Response {
							return requests.create(t, s.owner, aDirectory.path(inner), k, "raced")
						}, http.StatusCreated
						if entering == "move" {
							moved := s.mustCreate(t, s.owner, s.paths["/projects"], k, "raced")
							enter, entered = func(requests running) *webtest.Response {
								return requests.move(t, s.owner, k.path(moved), k.firstVersion(), inner)
							}, http.StatusNoContent
						}
						remove := func(requests running) *webtest.Response {
							return requests.delete(t, s.owner, aDirectory.path(doomed), firstVersion)
						}

						first, second := enter, remove
						if deleteFirst {
							first, second = remove, enter
						} else {
							holds <- committing.hold
						}
						one := s.concurrently(first)
						receive(t, "first change before its commit", committing.arrived)
						other := s.concurrently(second)
						processtest.WaitFor(t, "the second change to finish or wait for the first", func() bool {
							return len(other) > 0 || lockAwaited(t.Context(), t, s.pool)
						})
						if waited := len(other) == 0; waited != c.protected {
							t.Errorf("the second change waited: %v, want %v", waited, c.protected)
						}
						committing.release()
						in, deleted := receive(t, "answer to the first change", one), receive(t, "answer to the second", other)
						if deleteFirst {
							in, deleted = deleted, in
						}
						deleted.Expect(t, http.StatusNoContent)

						answers, parent, want := []int{entered}, inner, live
						switch {
						case c.protected && deleteFirst:
							answers, parent = []int{http.StatusConflict}, s.id("/projects")
							if entering == "create" {
								parent, want = "", ""
							}
						case c.protected:
							answers, want = []int{entered, http.StatusNotFound}, string(blobfs.StatusDeleting)
						}
						if !slices.Contains(answers, in.Status) {
							t.Errorf("the %s answered %d, want one of %v", entering, in.Status, answers)
						}
						id, at, status := s.raced(t, k)
						if at != parent || status != want {
							t.Errorf("the item is %q in %q, want %q in %q", status, at, want, parent)
						}
						if !c.protected {
							return
						}

						swept := []*v1.ObjectReference{directory(doomed), directory(inner)}
						if !deleteFirst {
							swept = append(swept, k.ref(id))
						}
						startService(t, stores)
						processtest.WaitFor(t, "a sweep to remove all of it", func() bool { return s.gone(t, swept...) })
						processtest.WaitFor(t, "the relay to publish every event", func() bool { return s.unpublishedEvents(t) == 0 })
						expectUnnamed(t, swept...)
					})
				}
			}
		}
	}
}

type renamesUnheld struct{ *tree.Service }

func (renamesUnheld) HoldAtAnyVersion(context.Context, sqlate.Session, string) error { return nil }

func TestARenameToATakenNameNeverDeadlocksWithItsDirectorysDelete(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		over     func(*tree.Service) changes.Tree
		deadlock bool
	}{
		{"holding the directory first", func(records *tree.Service) changes.Tree { return records }, false},
		{"without holding it", func(records *tree.Service) changes.Tree { return renamesUnheld{records} }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := serveTree(t, withoutSweeping, changesOver(c.over, changes.Options{}))
			ids := map[string]string{}
			for _, name := range []string{"a taken", "b locked", "c renamed"} {
				ids[name] = s.mustCreate(t, s.owner, s.paths["/projects"], aFile, name)
			}
			release := s.lockRow(t, file(ids["b locked"]))
			deleted := s.concurrently(func(requests running) *webtest.Response {
				return requests.delete(t, s.owner, s.paths["/projects"], firstVersion)
			})
			s.awaitLockWaits(t, "the delete to wait partway through the files", 1)
			renamed := s.concurrently(func(requests running) *webtest.Response {
				return requests.rename(t, s.owner, aFile.path(ids["c renamed"]), firstFileVersion, "a taken")
			})
			s.awaitLockWaits(t, "the rename to wait for the delete", 2)
			release()
			got := []int{receive(t, "answer to the delete", deleted).Status, receive(t, "answer to the rename", renamed).Status}
			if c.deadlock {
				if !slices.Contains(got, http.StatusInternalServerError) || !strings.Contains(s.log.String(), "deadlock") {
					t.Errorf("the delete and the rename answered %v, want PostgreSQL to end one as a deadlock:\n%s", got, s.log)
				}
				return
			}
			if want := []int{http.StatusNoContent, http.StatusNotFound}; !slices.Equal(got, want) {
				t.Errorf("the delete and the rename answered %v, want %v", got, want)
			}
		})
	}
}

func TestADirectorysSweepEndsWhenSpiceDBStopsAnsweringAndALaterOneFinishes(t *testing.T) {
	t.Parallel()
	stores, pool := createDatabase(t)
	spice := processtest.Forward(t, stores.SpiceDBEndpoint)
	stores.SpiceDBEndpoint = spice.Addr()
	var tried atomic.Int64
	s := plantTree(t, startService(t, stores, substituteWriter(func(w access.Writer) access.Writer {
		return clearingWriter{w, func(access.Resource) error {
			tried.Add(1)
			return nil
		}}
	})), pool)
	keeper, paths := s.addVault(t)
	branch := s.objectsAt(paths...)
	other := s.mustCreate(t, s.owner, s.paths["/"], aDirectory, "other")

	expectDeleted(t, s.answerAsSpiceDBFailsHolding(t, spice, "blobfs_directory", s.id("/projects"), "delete", func(requests running) *webtest.Response {
		return requests.delete(t, s.owner, s.paths["/projects"], firstVersion)
	}))
	processtest.WaitFor(t, "the pass to be logged", func() bool { return strings.Contains(s.log.String(), "the pass ended early") })
	if n := tried.Load(); n != 1 {
		t.Errorf("the pass tried %d items, want one", n)
	}
	s.expectStatus(t, string(blobfs.StatusDeleting), branch...)

	spice.Restore(t)
	processtest.WaitFor(t, "a check to succeed once SpiceDB is back", func() bool {
		return s.as(t, s.owner, s.paths["/"]).Status == http.StatusOK
	})
	for _, path := range paths {
		_ = s.as(t, keeper, s.paths[path]).Problem(t, http.StatusNotFound)
	}
	expectPage(t, s, keeper, "/api/search")

	expectDeleted(t, s.delete(t, s.owner, aDirectory.path(other), firstVersion))
	processtest.WaitFor(t, "the next sweep to finish the directory", func() bool { return s.gone(t, branch...) })
	expectUnnamed(t, branch...)
	s.mustCreate(t, s.owner, s.paths["/"], aDirectory, "projects")
}
