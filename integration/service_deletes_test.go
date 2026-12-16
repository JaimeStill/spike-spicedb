//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/blobfs/data"
	blobfspg "github.com/standards-lab/blobfs/postgres"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

func (s running) delete(t *testing.T, caller, path string, version int64) *webtest.Response {
	t.Helper()
	return s.Delete(t, path, calledBy(caller), webtest.IfMatch(version))
}

func (s *servedTree) versionOf(t *testing.T, path string) int64 {
	t.Helper()
	return s.placement(t, aFile, s.id(path)).version
}

func expectDeleted(t *testing.T, response *webtest.Response) {
	t.Helper()
	response.Expect(t, http.StatusNoContent)
	if len(response.Body) != 0 || response.Header.Get("ETag") != "" {
		t.Errorf("the ETag %q and the body %q, want neither", response.Header.Get("ETag"), response.Body)
	}
}

func TestTheServiceDeletesAFileAndFreesItsNameAtOnce(t *testing.T) {
	t.Parallel()
	s := serveTree(t)
	staffed, member, reader := s.createGroup(t, "staff"), newID(), newID()
	s.grant(t, access.Touch, sharing.GroupResource(staffed), "member", userSubject(member))
	for _, place := range []string{"/projects", "/payroll"} {
		t.Run("in "+place, func(t *testing.T) {
			id := s.id(place + map[string]string{"/projects": "/roadmap.md", "/payroll": "/salaries.md"}[place])
			item := access.Resource{Type: aFile.name, ID: id}
			name := s.placement(t, aFile, id).name
			s.grantRole(t, s.owner, aFile.path(id), userSubject(reader), "viewer").Expect(t, http.StatusNoContent)
			s.grantRole(t, s.owner, aFile.path(id), sharing.Group(staffed), "editor").Expect(t, http.StatusNoContent)
			for _, caller := range []string{reader, member} {
				s.as(t, caller, aFile.path(id)).Expect(t, http.StatusOK)
			}
			log, events := s.logOf(t, item), s.eventsAbout(t, id)
			if len(log) != 2 || events != 2 {
				t.Fatalf("%d log entries and %d events, want 2 of each", len(log), events)
			}

			expectDeleted(t, s.delete(t, s.owner, aFile.path(id), firstFileVersion))
			expectUnnamed(t, file(id))
			if status := rowOf(t, s.pool, file(id)); status != "" {
				t.Errorf("the file's row is %q, want none", status)
			}
			for _, caller := range []string{s.owner, reader, member, s.insider, s.fileReader} {
				_ = s.as(t, caller, aFile.path(id)).Problem(t, http.StatusNotFound)
			}
			_ = s.delete(t, s.owner, aFile.path(id), firstFileVersion).Problem(t, http.StatusNotFound)

			again := s.mustCreate(t, s.owner, s.paths["/projects"], aFile, "another "+name)
			if place == "/projects" {
				again = s.mustCreate(t, s.owner, s.paths[place], aFile, name)
			}
			for _, caller := range []string{reader, member} {
				_ = s.as(t, caller, aFile.path(again)).Problem(t, http.StatusNotFound)
			}

			processtest.WaitFor(t, "the relay to reach the deleted file's events", func() bool { return s.unpublishedEvents(t) == 0 })
			expectUnnamed(t, file(id))
			if got := s.logOf(t, item); !slices.Equal(got, log) || s.eventsAbout(t, id) != events {
				t.Errorf("the log of the deleted file is %v, with %d events, want %v and %d", got, s.eventsAbout(t, id), log, events)
			}
		})
	}
}

func TestARefusedDeleteRecordsNothing(t *testing.T) {
	t.Parallel()
	const forbidden, missing, mismatch = http.StatusForbidden, http.StatusNotFound, http.StatusPreconditionFailed
	s := serveTree(t)
	editor, fileOwner := newID(), newID()
	s.grant(t, access.Touch, s.resource("/projects"), "editor", userSubject(editor))
	s.grant(t, access.Touch, s.resource("/payroll/salaries.md"), "owner", userSubject(fileOwner))
	s.paths["a missing file"] = aFile.path(newID())
	for path, status := range map[string]string{"/projects/pending": "pending", "/projects/deleting": "deleting"} {
		id := s.mustCreate(t, s.owner, s.paths["/projects"], aFile, status)
		if _, err := s.pool.ExecContext(t.Context(), "UPDATE blobfs_file SET status = $1 WHERE id = $2", status, id); err != nil {
			t.Fatal(err)
		}
		s.paths[path] = aFile.path(id)
	}
	before := s.recorded(t)
	relations := relationsOf(t, file(s.id("/projects/roadmap.md")))
	for _, c := range []struct {
		name, caller, path string
		off                int64
		want               int
	}{
		{"the root's viewer", s.viewer, "/projects/roadmap.md", 0, forbidden},
		{"the root's viewer, at another version", s.viewer, "/projects/roadmap.md", 1, forbidden},
		{"an editor", editor, "/projects/roadmap.md", 0, forbidden},
		{"a stranger", s.stranger, "/projects/roadmap.md", 0, missing},
		{"a stranger, at another version", s.stranger, "/projects/roadmap.md", 1, missing},
		{"the root's viewer", s.viewer, "/payroll/salaries.md", 0, missing},
		{"the file's viewer", s.fileReader, "/payroll/salaries.md", 0, forbidden},
		{"the file's owner, at another version", fileOwner, "/payroll/salaries.md", 1, mismatch},
		{"the root's owner, who can't open it, at another version", s.owner, "/payroll/salaries.md", -1, mismatch},
		{"the root's owner", s.owner, "/projects/roadmap.md", 1, mismatch},
		{"the root's owner", s.owner, "a missing file", 0, missing},
		{"the root's owner", s.owner, "/projects/pending", 0, missing},
		{"the root's owner", s.owner, "/projects/deleting", 0, missing},
	} {
		t.Run(fmt.Sprintf("%s deletes %s", c.name, c.path), func(t *testing.T) {
			version := firstFileVersion
			if strings.Contains(s.paths[c.path], "/api/files/") && c.path != "a missing file" {
				version = s.versionOf(t, c.path)
			}
			_ = s.delete(t, c.caller, s.paths[c.path], version+c.off).Problem(t, c.want)
		})
	}
	_ = s.Delete(t, s.paths["/projects/roadmap.md"], calledBy(s.owner)).Problem(t, http.StatusPreconditionRequired)
	s.expectRecorded(t, before)
	expectRelations(t, file(s.id("/projects/roadmap.md")), relations)

	expectDeleted(t, s.delete(t, fileOwner, s.paths["/payroll/salaries.md"], s.versionOf(t, "/payroll/salaries.md")))
	expectUnnamed(t, file(s.id("/payroll/salaries.md")))
}

func refusingToClearAnything(a *service.App) {
	substituteWriter(func(w access.Writer) access.Writer { return clearingWriter{w, refusingToClear} })(a)
}

func TestADeletedFileIsGoneFromEveryListBeforeItsCleanup(t *testing.T) {
	t.Parallel()
	stores, pool := createDatabase(t)
	s := plantTree(t, startService(t, stores, refusingToClearAnything), pool)
	shared := newID()
	roadmap, beside := file(s.id("/projects/roadmap.md")), s.mustCreate(t, s.owner, s.paths["/projects"], aFile, "beside.md")
	s.paths["/projects/beside.md"] = aFile.path(beside)
	for _, id := range []string{roadmap.ObjectId, beside} {
		s.grantRole(t, s.owner, aFile.path(id), userSubject(shared), "viewer").Expect(t, http.StatusNoContent)
	}
	kept, gone := s.entry("/projects/beside.md", "beside.md", "file", false), s.entry("/projects/roadmap.md", "roadmap.md", "file", false)
	lists := []string{s.paths["/projects"] + "/entries", "/api/search?q=.md", "/api/shared"}
	callers := []string{s.viewer, s.viewer, shared}
	for i, path := range lists {
		expectPage(t, s, callers[i], path, kept, gone)
	}

	expectDeleted(t, s.delete(t, s.owner, s.paths["/projects/roadmap.md"], s.versionOf(t, "/projects/roadmap.md")))
	if status := rowOf(t, pool, roadmap); status != string(blobfs.StatusDeleting) || len(naming(t, roadmap)) != 2 {
		t.Fatalf("the row is %q and SpiceDB names the file in %v, want nothing cleaned yet", status, naming(t, roadmap))
	}
	for i, path := range lists {
		expectLists(t, "GET "+path, func() (bool, string) {
			got := webtest.Decode[page](t, s.as(t, callers[i], path), http.StatusOK)
			if got.Total > 1 || slices.ContainsFunc(got.Items, func(e map[string]any) bool { return e["id"] == roadmap.ObjectId }) {
				t.Errorf("GET %s: %+v holds or counts the deleted file", path, got)
			}
			return len(got.Items) == 1 && got.Total == 1, fmt.Sprintf("%+v, want %v alone", got, kept)
		})
	}
	target := s.paths["/projects/roadmap.md"]
	for name, response := range map[string]*webtest.Response{
		"open":        s.as(t, shared, target),
		"access list": s.as(t, s.owner, target+"/access"),
		"rename":      s.rename(t, s.owner, target, firstFileVersion, "renamed"),
		"move":        s.move(t, s.owner, target, firstFileVersion, blobfs.RootID),
		"grant":       s.grantRole(t, s.owner, target, userSubject(newID()), "viewer"),
		"delete":      s.delete(t, s.owner, target, firstFileVersion+1),
	} {
		if response.Status != http.StatusNotFound {
			t.Errorf("%s on the deleted file: %d, want 404", name, response.Status)
		}
	}
	for _, part := range []string{"level=WARN", "the sweeper will finish its cleanup", roadmap.ObjectId} {
		if !strings.Contains(s.log.String(), part) {
			t.Errorf("the log lacks %q:\n%s", part, s.log)
		}
	}

	s.change(t, s.owner, "/projects", "restrict").Expect(t, http.StatusNoContent)
	processtest.WaitFor(t, "the relay to publish every event past the failed cleanup", func() bool { return s.unpublishedEvents(t) == 0 })

	recent := file(beside)
	expectDeleted(t, s.delete(t, s.owner, aFile.path(beside), firstFileVersion))
	age(t, pool, roadmap)
	startService(t, stores)
	processtest.WaitFor(t, "the next start to finish the file over a minute old", func() bool { return rowOf(t, pool, roadmap) == "" })
	expectUnnamed(t, roadmap)
	if status := rowOf(t, pool, recent); status != string(blobfs.StatusDeleting) || len(naming(t, recent)) == 0 {
		t.Errorf("the file just deleted is %q, named in %v, want it left for a later pass", status, naming(t, recent))
	}
}

func TestTheSweeperFinishesADeleteSpiceDBMissed(t *testing.T) {
	t.Parallel()
	s, spice, stores := serveStoresThroughForwarder(t)
	path := "/projects/roadmap.md"
	f, version := file(s.id(path)), s.versionOf(t, path)
	expectDeleted(t, s.answerAsSpiceDBFailsHolding(t, spice, "blobfs_file", f.ObjectId, "delete", func(requests running) *webtest.Response {
		return requests.delete(t, s.owner, s.paths[path], version)
	}))
	if status := rowOf(t, s.pool, f); status != string(blobfs.StatusDeleting) || len(naming(t, f)) == 0 {
		t.Fatalf("the row is %q and SpiceDB names the file in %v, want nothing cleaned", status, naming(t, f))
	}

	spice.Restore(t)
	processtest.WaitFor(t, "a check to succeed once SpiceDB is back", func() bool {
		return s.as(t, s.owner, s.paths["/projects"]).Status == http.StatusOK
	})
	_ = s.create(t, s.owner, s.paths["/projects"], aFile, "roadmap.md").Problem(t, http.StatusConflict)
	age(t, s.pool, f)
	startService(t, stores)
	processtest.WaitFor(t, "the sweeper to finish the delete", func() bool { return rowOf(t, s.pool, f) == "" })
	expectUnnamed(t, f)
	s.mustCreate(t, s.owner, s.paths["/projects"], aFile, "roadmap.md")
}

func TestADeleteThatCannotBeCheckedDeletesNothing(t *testing.T) {
	t.Parallel()
	s, spice := serveTreeThroughForwarder(t)
	before, version := s.recorded(t), s.versionOf(t, "/projects/roadmap.md")
	spice.Sever()
	_ = s.delete(t, s.owner, s.paths["/projects/roadmap.md"], version).Problem(t, http.StatusServiceUnavailable)
	s.expectRecorded(t, before)
}

func TestADeleteRefusesAnItemThatChangedSinceItsCheck(t *testing.T) {
	t.Parallel()
	between := make(chan func(), 1)
	s := serveTree(t, interruptedBy(between))
	for _, k := range kinds {
		for _, c := range []struct {
			edit edit
			want int
		}{{renaming, http.StatusPreconditionFailed}, {moving, http.StatusPreconditionFailed}, {marking, http.StatusNotFound}} {
			t.Run("a "+k.name+" "+c.edit.name, func(t *testing.T) {
				id := s.mustCreate(t, s.owner, s.paths["/projects"], k, c.edit.name)
				between <- func() {
					if err := c.edit.on(t.Context(), s.records, k, id); err != nil {
						t.Errorf("the %s wasn't %s: %v", k.name, c.edit.name, err)
					}
				}
				_ = s.delete(t, s.owner, k.path(id), k.firstVersion()).Problem(t, c.want)
				if len(naming(t, k.ref(id))) == 0 {
					t.Errorf("the refused delete cleared the %s", k.name)
				}
			})
		}
	}
}

type unheldDeletes struct{ *tree.Service }

func (unheldDeletes) DeleteFile(ctx context.Context, tx *sqlate.Tx, id string, version int64) error {
	blobs, err := openBlobs(blobfspg.Engine)
	if err != nil {
		return err
	}
	_, err = blobs.Files.Delete(ctx, tx, id, data.VersionOptions{Version: version})
	return err
}

func (unheldDeletes) DeleteDirectory(ctx context.Context, tx *sqlate.Tx, id string, version int64) error {
	blobs, err := openBlobs(blobfspg.Engine)
	if err != nil {
		return err
	}
	_, err = blobs.Directories.MarkDeleting(ctx, tx, id, data.VersionOptions{Version: version})
	return err
}

func (s *servedTree) awaitLockWaits(t *testing.T, what string, n int) {
	t.Helper()
	processtest.WaitFor(t, what, func() bool {
		var waiting int
		if err := s.pool.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		return waiting == n
	})
}

func (s *servedTree) lockRow(t *testing.T, item *v1.ObjectReference) (release func()) {
	t.Helper()
	blocking, err := s.pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blocking.Rollback() })
	if _, err := blocking.ExecContext(t.Context(), "SELECT 1 FROM blobfs_"+item.ObjectType+" WHERE id = $1 FOR UPDATE", item.ObjectId); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := blocking.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOfTwoDeletesAtOnceOneSucceeds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		over func(*tree.Service) changes.Tree
		want []int
	}{
		{"refusing the second", func(records *tree.Service) changes.Tree { return records }, []int{http.StatusNoContent, http.StatusNotFound}},
		{"taking blobfs's answer alone", func(records *tree.Service) changes.Tree { return unheldDeletes{records} }, []int{http.StatusNoContent, http.StatusNoContent}},
	} {
		for path, k := range map[string]kind{"/projects": aDirectory, "/projects/roadmap.md": aFile} {
			t.Run(k.name+", "+c.name, func(t *testing.T) {
				t.Parallel()
				s := serveTree(t, changesOver(c.over, changes.Options{}), refusingToClearAnything)
				item := k.ref(s.id(path))
				version := s.placement(t, k, item.ObjectId).version
				release := s.lockRow(t, item)
				remove := func(requests running) *webtest.Response {
					return requests.delete(t, s.owner, s.paths[path], version)
				}
				one, other := s.concurrently(remove), s.concurrently(remove)
				s.awaitLockWaits(t, "both deletes to wait for a lock", 2)
				release()
				got := []int{receive(t, "answer to one delete", one).Status, receive(t, "answer to the other", other).Status}
				if slices.Sort(got); !slices.Equal(got, c.want) {
					t.Errorf("the two deletes answered %v, want %v", got, c.want)
				}
			})
		}
	}
}

func TestAnAccessListHidesAnItemDeletedSinceItsCheck(t *testing.T) {
	t.Parallel()
	between := make(chan func(), 1)
	s := serveTree(t, interruptedBy(between))
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			id := s.mustCreate(t, s.owner, s.paths["/projects"], k, "deleted "+k.name)
			s.as(t, s.owner, k.path(id)+"/access").Expect(t, http.StatusOK)
			between <- func() {
				if err := marking.on(t.Context(), s.records, k, id); err != nil {
					t.Errorf("the %s wasn't deleted: %v", k.name, err)
				}
			}
			_ = s.as(t, s.owner, k.path(id)+"/access").Problem(t, http.StatusNotFound)
		})
	}
}

type stuckWriter struct {
	access.Writer
	reached chan struct{}
}

func (w stuckWriter) Clear(ctx context.Context, _ access.Resource) (string, error) {
	w.reached <- struct{}{}
	<-ctx.Done()
	return "", ctx.Err()
}

func TestAShutdownDuringASweepStopsInTimeAndTheNextStartResumes(t *testing.T) {
	t.Parallel()
	stores, pool := createDatabase(t)
	over, stop := startStoppable(t, stores, refusingToClearAnything)
	s := plantTree(t, over, pool)
	var deleted []*v1.ObjectReference
	for _, path := range []string{"/projects/roadmap.md", "/payroll/salaries.md"} {
		expectDeleted(t, s.delete(t, s.owner, s.paths[path], s.versionOf(t, path)))
		deleted = append(deleted, file(s.id(path)))
	}
	age(t, pool, deleted...)
	staff := s.createGroup(t, "staff")
	s.grant(t, access.Touch, sharing.GroupResource(staff), "member", userSubject(s.stranger))
	_ = s.deleteGroup(t, s.owner, staff).Problem(t, http.StatusServiceUnavailable)
	ageGroups(t, pool)
	s.change(t, s.owner, "/projects", "restrict").Expect(t, http.StatusNoContent)
	stop()
	if _, err := pool.ExecContext(t.Context(), `UPDATE messaging_outbox SET published_at = NULL, header = header - 'ce-time'
		WHERE seq = (SELECT max(seq) FROM messaging_outbox)`); err != nil {
		t.Fatal(err)
	}

	reached := make(chan struct{}, 8)
	again, stop := startStoppable(t, stores, substituteWriter(func(w access.Writer) access.Writer { return stuckWriter{w, reached} }))
	s.running = again
	for range 2 {
		receive(t, "clearing by each sweeper, of an item and of a group", reached)
	}
	processtest.WaitFor(t, "the relay to hold the restrict's event", func() bool { return s.unclaimedEvents(t.Context(), t) == 0 })
	if n := s.unpublishedEvents(t); n != 1 {
		t.Fatalf("%d events are unpublished as the service is told to stop, want the one in hand", n)
	}
	began := time.Now()
	stop()
	if took := time.Since(began); took > 12*time.Second {
		t.Errorf("the service took %v to stop", took)
	}
	if n := s.unpublishedEvents(t); n != 0 {
		t.Errorf("%d events are unpublished after the stop, want none:\n%s", n, again.log)
	}
	if strings.Contains(again.log.String(), "drain") || len(reached) != 0 {
		t.Errorf("a sweeper was cut off, or tried %d more:\n%s", len(reached), again.log)
	}
	for _, f := range deleted {
		if rowOf(t, pool, f) != string(blobfs.StatusDeleting) {
			t.Errorf("the file %s is gone, and nothing cleared it", f.ObjectId)
		}
	}

	if cleanupsDue(t, pool) != 1 {
		t.Error("the group is forgotten, and nothing cleared it")
	}

	startService(t, stores)
	processtest.WaitFor(t, "the next start to finish both files and the group", func() bool {
		return rowOf(t, pool, deleted[0]) == "" && rowOf(t, pool, deleted[1]) == "" && cleanupsDue(t, pool) == 0
	})
	expectUnnamed(t, append(deleted, group(staff))...)
}
