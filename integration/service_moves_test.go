//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/blobfs/data"
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

func (k kind) path(id string) string { return "/api/" + k.collection + "/" + id }

func (k kind) firstVersion() int64 {
	if k.name == aFile.name {
		return firstFileVersion
	}
	return firstVersion
}

func (s running) rename(t *testing.T, caller, path string, version int64, name string) *webtest.Response {
	t.Helper()
	return s.Post(t, path+"/rename", map[string]any{"name": name}, webtest.Header{Name: identity.Header, Value: caller}, webtest.IfMatch(version))
}

func (s running) move(t *testing.T, caller, path string, version int64, parentID string) *webtest.Response {
	t.Helper()
	return s.Post(t, path+"/move", map[string]any{"parent_id": parentID}, webtest.Header{Name: identity.Header, Value: caller}, webtest.IfMatch(version))
}

func expectVersion(t *testing.T, response *webtest.Response, version int64) {
	t.Helper()
	response.Expect(t, http.StatusNoContent)
	if etag := response.Header.Get("ETag"); etag != fmt.Sprintf(`"%d"`, version) || len(response.Body) != 0 {
		t.Errorf("ETag %s and the body %q, want version %d and nothing", etag, response.Body, version)
	}
}

type location struct {
	parentID, name string
	version        int64
}

func (s *servedTree) placement(t *testing.T, k kind, id string) location {
	t.Helper()
	column := map[string]string{"directory": "parent_id", "file": "directory_id"}[k.name]
	var p location
	if err := s.pool.QueryRowContext(t.Context(), "SELECT "+column+", name, version FROM blobfs_"+k.name+" WHERE id = $1", id).Scan(&p.parentID, &p.name, &p.version); err != nil {
		t.Fatal(err)
	}
	return p
}

func (s *servedTree) expectPlaced(t *testing.T, k kind, id string, want location) {
	t.Helper()
	if got := s.placement(t, k, id); got != want {
		t.Errorf("the %s is recorded at %+v, want %+v", k.name, got, want)
	}
}

func (k kind) links(parentID string, restricted bool) map[string]string {
	links := map[string]string{"parent": "directory:" + parentID}
	if k.name == aDirectory.name && !restricted {
		links["access_parent"] = links["parent"]
	}
	return links
}

func expectRelations(t *testing.T, item *v1.ObjectReference, want map[string]string) {
	t.Helper()
	if got := relationsOf(t, item); !maps.Equal(got, want) {
		t.Errorf("SpiceDB holds %v, want %v alone", got, want)
	}
}

type staff map[string]map[string]string

func (s *servedTree) hire(t *testing.T, paths ...string) staff {
	t.Helper()
	hired := staff{}
	for _, path := range paths {
		hired[path] = map[string]string{}
		for relation := range grants {
			id := newID()
			hired[path][relation] = id
			s.grant(t, access.Touch, access.Resource{Type: "directory", ID: s.id(path)}, relation, access.Subject{Type: "user", ID: id})
		}
	}
	return hired
}

var reach = map[string]struct{ full, manage []string }{
	"/":                 {full: []string{"/"}},
	"/projects":         {full: []string{"/", "/projects"}},
	"/archive":          {full: []string{"/", "/archive"}},
	"/payroll":          {full: []string{"/payroll"}, manage: []string{"/"}},
	"/payroll/payslips": {full: []string{"/payroll", "/payroll/payslips"}, manage: []string{"/"}},
}

func (hired staff) expectAccess(t *testing.T, place string, restricted bool, resources map[*v1.ObjectReference]map[string]string) {
	t.Helper()
	token := write(t, relate(directory(blobfs.RootID), "viewer", user(newID())))
	from := reach[place]
	for path, relations := range hired {
		for relation, id := range relations {
			var gives []string
			switch {
			case slices.Contains(from.full, path) && !restricted:
				gives = grants[relation]
			case relation == "owner" && slices.Contains(slices.Concat(from.full, from.manage), path):
				gives = []string{"manage"}
			}
			for resource, operations := range resources {
				for operation, base := range operations {
					expect(t, token, party{path + "'s " + relation, user(id)}, operation, when(slices.Contains(gives, base)), resource)
				}
			}
		}
	}
}

func (s *servedTree) addArchive(t *testing.T) {
	t.Helper()
	s.addDirectory(t, "/archive", "archive", access.Resource{Type: "directory", ID: blobfs.RootID}, false)
}

func TestTheServiceMovesDirectoriesAndFiles(t *testing.T) {
	t.Parallel()
	s := serveTree(t, direct)
	s.addArchive(t)
	hired := s.hire(t, slices.Collect(maps.Keys(reach))...)
	both := newID()
	for _, path := range []string{"/", "/payroll"} {
		s.grant(t, access.Touch, access.Resource{Type: "directory", ID: s.id(path)}, "owner", access.Subject{Type: "user", ID: both})
	}
	above := hired["/"]["owner"]

	for _, c := range []struct{ name, caller, from, to string }{
		{"the root's owner", above, "/projects", "/archive"},
		{"an owner of both", both, "/projects", "/payroll"},
		{"the root's owner", above, "/payroll", "/projects"},
		{"the root's owner", above, "/payroll/payslips", "/"},
		{"an owner of both", both, "/projects", "/payroll/payslips"},
	} {
		for _, item := range []struct {
			name string
			kind
			restricted bool
		}{
			{"a directory", aDirectory, false},
			{"a restricted directory", aDirectory, true},
			{"a file", aFile, false},
		} {
			t.Run(fmt.Sprintf("%s moves %s from %s into %s", c.name, item.name, c.from, c.to), func(t *testing.T) {
				name := fmt.Sprintf("%s from %s", item.name, s.id(c.from)+s.id(c.to))
				id := s.mustCreate(t, both, s.paths[c.from], item.kind, name)
				path, resources := item.path(id), map[*v1.ObjectReference]map[string]string{item.ref(id): item.operations}
				if item.name != "a file" {
					beneath := s.mustCreate(t, both, path, aFile, "beneath.md")
					resources[file(beneath)] = fileOperations
				}
				own := party{"the item's viewer", user(newID())}
				s.grant(t, access.Touch, access.Resource{Type: item.kind.name, ID: id}, "viewer", access.Subject{Type: "user", ID: own.ref.Object.ObjectId})
				if item.restricted {
					s.post(t, both, path+"/restrict").Expect(t, http.StatusNoContent)
				}
				hired.expectAccess(t, c.from, item.restricted, resources)
				before, events := s.placement(t, item.kind, id), s.eventsAbout(t, id)

				expectVersion(t, s.move(t, c.caller, path, before.version, s.id(c.to)), before.version+1)

				hired.expectAccess(t, c.to, item.restricted, resources)
				s.expectPlaced(t, item.kind, id, location{s.id(c.to), name, before.version + 1})
				links := item.links(s.id(c.to), item.restricted)
				links["viewer"] = "user:" + own.ref.Object.ObjectId
				expectRelations(t, item.ref(id), links)
				if n := s.eventsAbout(t, id) - events; n != 1 {
					t.Errorf("the move recorded %d events, want 1", n)
				}
				opens := http.StatusOK
				if item.restricted || slices.Contains(reach[c.to].manage, "/") {
					opens = http.StatusForbidden
				}
				s.as(t, above, path).Expect(t, opens)
				s.as(t, own.ref.Object.ObjectId, path).Expect(t, http.StatusOK)
			})
		}
	}
}

type state struct {
	recorded
	versions int64
}

func (s *servedTree) state(t *testing.T) state {
	t.Helper()
	found := state{recorded: s.recorded(t)}
	if err := s.pool.QueryRowContext(t.Context(), `SELECT (SELECT sum(version) FROM blobfs_directory) +
		(SELECT sum(version) FROM blobfs_file)`).Scan(&found.versions); err != nil {
		t.Fatal(err)
	}
	return found
}

func (s *servedTree) expectState(t *testing.T, want state) {
	t.Helper()
	if got := s.state(t); got != want {
		t.Errorf("PostgreSQL holds %+v, want %+v", got, want)
	}
}

func TestTheServiceRefusesToRenameOrMove(t *testing.T) {
	t.Parallel()
	const bad, forbidden, missing, conflict = http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict
	s := serveTree(t, direct)
	s.addArchive(t)
	hired := s.hire(t, "/", "/projects", "/archive", "/payroll")
	root, projects, payroll := hired["/"], hired["/projects"], hired["/payroll"]
	s.paths["a missing directory"] = aDirectory.path(newID())
	s.paths["a malformed id"] = "/api/directories/payroll"
	s.addDirectory(t, "a directory being deleted", "closing", access.Resource{Type: "directory", ID: blobfs.RootID}, false)
	if err := marking.on(t.Context(), s.records, s.id("a directory being deleted")); err != nil {
		t.Fatal(err)
	}

	for _, k := range kinds {
		open := k.path(s.mustCreate(t, root["owner"], s.paths["/projects"], k, "open"))
		hidden := k.path(s.mustCreate(t, payroll["owner"], s.paths["/payroll"], k, "hidden"))
		s.mustCreate(t, root["owner"], s.paths["/projects"], k, "taken")
		s.mustCreate(t, root["owner"], s.paths["/archive"], k, "open")
		deleting := s.mustCreate(t, root["owner"], s.paths["/projects"], k, "deleting")
		if err := marking.onItem(t.Context(), s.records, k, deleting); err != nil {
			t.Fatal(err)
		}
		paths := map[string]string{
			"the open one": open, "the hidden one": hidden, "one being deleted": k.path(deleting), "a missing one": k.path(newID()),
		}
		if k.name == aFile.name {
			pending := s.mustCreate(t, root["owner"], s.paths["/projects"], k, "pending")
			if _, err := s.pool.ExecContext(t.Context(), "UPDATE blobfs_file SET status = 'pending' WHERE id = $1", pending); err != nil {
				t.Fatal(err)
			}
			paths["one pending"] = k.path(pending)
		}
		before := s.state(t)

		for _, c := range []struct {
			name, caller, item string
			want               int
		}{
			{"the root's viewer", root["viewer"], "the open one", forbidden},
			{"the root's editor", root["editor"], "the hidden one", missing},
			{"the root's owner", root["owner"], "the hidden one", forbidden},
			{"the restricted directory's viewer", payroll["viewer"], "the hidden one", forbidden},
			{"the restricted directory's owner", payroll["owner"], "the open one", missing},
			{"a stranger", s.stranger, "the open one", missing},
			{"a stranger", s.stranger, "the hidden one", missing},
			{"the root's owner", root["owner"], "a missing one", missing},
			{"the root's owner", root["owner"], "one being deleted", missing},
			{"the root's owner", root["owner"], "one pending", missing},
		} {
			path, ok := paths[c.item]
			if !ok {
				continue
			}
			t.Run(fmt.Sprintf("%s may not rename a %s, %s", c.name, k.name, c.item), func(t *testing.T) {
				for _, version := range []int64{k.firstVersion(), 9} {
					_ = s.rename(t, c.caller, path, version, "refused").Problem(t, c.want)
				}
			})
		}
		for _, c := range []struct {
			name, caller, item, to string
			want                   int
		}{
			{"the root's editor", root["editor"], "the open one", "/archive", forbidden},
			{"the root's viewer", root["viewer"], "the open one", "/archive", forbidden},
			{"the root's editor", root["editor"], "the hidden one", "/archive", missing},
			{"the restricted directory's editor", payroll["editor"], "the hidden one", "/archive", forbidden},
			{"a stranger", s.stranger, "the open one", "/archive", missing},
			{"the root's owner", root["owner"], "a missing one", "/archive", missing},
			{"the root's owner", root["owner"], "one being deleted", "/archive", missing},
			{"the root's owner", root["owner"], "one pending", "/archive", missing},
			{"the root's owner, who can't create there,", root["owner"], "the open one", "/payroll", forbidden},
			{"an owner who can't see there", projects["owner"], "the open one", "/archive", missing},
			{"the restricted directory's owner", payroll["owner"], "the hidden one", "/projects", missing},
			{"the root's owner", root["owner"], "the open one", "a missing directory", missing},
			{"the root's owner", root["owner"], "the open one", "a directory being deleted", missing},
			{"the root's owner", root["owner"], "the open one", "a malformed id", bad},
		} {
			path, ok := paths[c.item]
			if !ok {
				continue
			}
			t.Run(fmt.Sprintf("%s may not move a %s, %s, into %s", c.name, k.name, c.item, c.to), func(t *testing.T) {
				for _, version := range []int64{k.firstVersion(), 9} {
					_ = s.move(t, c.caller, path, version, s.id(c.to)).Problem(t, c.want)
				}
			})
		}

		t.Run("a "+k.name+"'s version, name, and place", func(t *testing.T) {
			for _, c := range []struct {
				what   string
				answer *webtest.Response
				want   int
			}{
				{"a rename with no version", s.Post(t, open+"/rename", map[string]any{"name": "a"}, webtest.Header{Name: identity.Header, Value: s.owner}), http.StatusPreconditionRequired},
				{"a move with no version", s.Post(t, open+"/move", map[string]any{"parent_id": s.id("/archive")}, webtest.Header{Name: identity.Header, Value: s.owner}), http.StatusPreconditionRequired},
				{"a rename at another version", s.rename(t, s.owner, open, 9, "a"), http.StatusPreconditionFailed},
				{"a move at another version", s.move(t, s.owner, open, 9, blobfs.RootID), http.StatusPreconditionFailed},
				{"a rename to a name refused", s.rename(t, s.owner, open, k.firstVersion(), "a/b"), bad},
				{"a rename to a taken name", s.rename(t, s.owner, open, k.firstVersion(), "taken"), conflict},
				{"a rename to the name of one being deleted", s.rename(t, s.owner, open, k.firstVersion(), "deleting"), conflict},
				{"a move to where its name is taken", s.move(t, s.owner, open, k.firstVersion(), s.id("/archive")), conflict},
				{"a move to where it is", s.move(t, s.owner, open, k.firstVersion(), s.id("/projects")), bad},
			} {
				if p := c.answer.Problem(t, c.want); p.Type != web.ProblemTypeBlank {
					t.Errorf("%s: %+v, want a problem of no type", c.what, p)
				}
			}
		})
		t.Run("a refusal of a "+k.name+" changes nothing", func(t *testing.T) { s.expectState(t, before) })
	}

	t.Run("the root", func(t *testing.T) {
		before := s.state(t)
		for caller, want := range map[string]int{root["owner"]: bad, root["viewer"]: forbidden, s.stranger: missing} {
			_ = s.rename(t, caller, s.paths["/"], firstVersion, "refused").Problem(t, want)
			_ = s.move(t, caller, s.paths["/"], firstVersion, s.id("/projects")).Problem(t, want)
		}
		s.expectState(t, before)
	})
	t.Run("a directory beneath itself", func(t *testing.T) {
		outer := s.mustCreate(t, s.owner, s.paths["/projects"], aDirectory, "outer")
		inner := s.mustCreate(t, s.owner, aDirectory.path(outer), aDirectory, "inner")
		before := s.state(t)
		for _, into := range []string{outer, inner} {
			if p := s.move(t, s.owner, aDirectory.path(outer), firstVersion, into).Problem(t, conflict); p.Detail != "a directory can't move into itself or a directory beneath it" {
				t.Errorf("the refusal says %q, want that it is a cycle", p.Detail)
			}
		}
		s.expectState(t, before)
	})
}

func TestARenameWritesNothingToSpiceDBAndNoEvent(t *testing.T) {
	t.Parallel()
	var writes atomic.Int64
	s := serveTree(t, direct, func(a *service.App) {
		n := a.Nodes()
		a.Graph().Replace(n.Relationships, func(scope *graph.Scope) (*access.Relationships, error) {
			return access.NewRelationships(hookedWriter{scope.Use(n.AccessProvider), func() error {
				writes.Add(1)
				return nil
			}}), nil
		})
	})
	s.addArchive(t)
	editor := newID()
	s.grant(t, access.Touch, access.Resource{Type: "directory", ID: blobfs.RootID}, "editor", access.Subject{Type: "user", ID: editor})
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			id := s.mustCreate(t, s.owner, s.paths["/projects"], k, "draft")
			processtest.WaitFor(t, "the relay to apply the create", func() bool { return s.unpublishedEvents(t) == 0 })
			links, events, written := relationsOf(t, k.ref(id)), s.recorded(t).events, writes.Load()

			version := k.firstVersion()
			for _, name := range []string{"plan", "plan", "final plan"} {
				expectVersion(t, s.rename(t, editor, k.path(id), version, name), version+1)
				version++
				s.expectPlaced(t, k, id, location{s.id("/projects"), name, version})
			}
			opened := webtest.Decode[map[string]any](t, s.as(t, s.viewer, k.path(id)), http.StatusOK)
			if opened["name"] != "final plan" || opened["version"] != float64(version) {
				t.Errorf("the record is %v, want final plan at version %d", opened, version)
			}
			if got := s.recorded(t).events; got != events {
				t.Errorf("the outbox holds %d rows, want the %d from before", got, events)
			}
			if got := writes.Load(); got != written {
				t.Errorf("SpiceDB took %d writes, want none", got-written)
			}
			expectRelations(t, k.ref(id), links)

			expectVersion(t, s.move(t, s.owner, k.path(id), version, s.id("/archive")), version+1)
			if writes.Load() == written || s.recorded(t).events != events+1 {
				t.Error("a move left no SpiceDB write or no event, so the test couldn't have seen a rename's")
			}
		})
	}
}

func TestTheServiceRenamesAndMovesNothingWhenItCannotCheck(t *testing.T) {
	t.Parallel()
	var spice *processtest.Forwarder
	s := serveTree(t, func(endpoint string) string {
		spice = processtest.Forward(t, endpoint)
		return spice.Addr()
	})
	s.addArchive(t)
	before := s.state(t)
	spice.Sever()
	for path, k := range map[string]kind{"/projects": aDirectory, "/projects/roadmap.md": aFile} {
		for operation, response := range map[string]*webtest.Response{
			"rename": s.rename(t, s.owner, s.paths[path], k.firstVersion(), "unchecked"),
			"move":   s.move(t, s.owner, s.paths[path], k.firstVersion(), s.id("/archive")),
		} {
			if p := response.Problem(t, http.StatusServiceUnavailable); p.Type != web.ProblemTypeBlank || p.Extras["id"] != nil {
				t.Errorf("%s %s: %+v, want a problem of no type that names no item", operation, path, p)
			}
		}
	}
	s.expectState(t, before)
}

func TestTheServicesRelayAppliesAMoveSpiceDBMissed(t *testing.T) {
	t.Parallel()
	const ok, missing = http.StatusOK, http.StatusNotFound
	for path, k := range map[string]kind{"/payroll/payslips": aDirectory, "/payroll/payslips/december.md": aFile} {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			var spice *processtest.Forwarder
			s := serveTree(t, func(endpoint string) string {
				spice = processtest.Forward(t, endpoint)
				return spice.Addr()
			})
			s.addArchive(t)
			from, to, id := s.placement(t, k, s.id(path)), s.id("/archive"), s.id(path)
			s.as(t, s.insider, s.paths[path]).Expect(t, ok)
			s.as(t, s.viewer, s.paths[path]).Expect(t, missing)

			p := s.sendAsSpiceDBFails(t, spice, "/archive", "move", func(requests running) *webtest.Response {
				return requests.move(t, s.owner, s.paths[path], from.version, to)
			})
			if p.Type != items.NotAppliedType || p.Extras["id"] != id {
				t.Errorf("%+v, want %s about %s", p, items.NotAppliedType, id)
			}
			s.expectPlaced(t, k, id, location{to, from.name, from.version + 1})
			if n := s.eventsAbout(t, id); n != 1 {
				t.Errorf("the move recorded %d events, want 1", n)
			}
			expectRelations(t, k.ref(id), k.links(from.parentID, false))

			spice.Restore(t)
			processtest.WaitFor(t, "the relay to apply the move", func() bool { return s.unpublishedEvents(t) == 0 })
			expectRelations(t, k.ref(id), k.links(to, false))
			processtest.WaitFor(t, "a check to be answered once SpiceDB is back", func() bool {
				return s.as(t, s.viewer, s.paths[path]).Status == ok
			})
			s.as(t, s.insider, s.paths[path]).Expect(t, missing)
		})
	}
}

func TestTheServiceRefusesARenameOrMoveOfWhatChangedSinceItsCheck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		substitutes []func(*service.App)
		edits       []edit
		guarded     bool
	}{
		{"guarded", nil, []edit{renaming, moving, marking}, true},
		{"without the guard", []func(*service.App){withoutTheGuard}, []edit{renaming, moving}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			between := make(chan func(), 2)
			s := serveTree(t, direct, append(slices.Clone(c.substitutes), interruptedBy(between))...)
			s.addArchive(t)
			projects := access.Resource{Type: "directory", ID: s.id("/projects")}
			for _, k := range kinds {
				for _, e := range c.edits {
					for _, r := range []struct {
						operation, changed string
						status             int
						events             int
					}{
						{"rename", "item", http.StatusPreconditionFailed, 0},
						{"move", "item", http.StatusPreconditionFailed, 1},
						{"move", "destination", http.StatusConflict, 1},
					} {
						t.Run(fmt.Sprintf("%s a %s, its %s %s", r.operation, k.name, r.changed, e.name), func(t *testing.T) {
							name := fmt.Sprintf("%s %s %s %s", r.operation, k.name, r.changed, e.name)
							destination := s.addDirectory(t, "to "+name, "to "+name, projects, false)
							id := s.mustCreate(t, s.owner, s.paths["/archive"], k, name)
							edited, on := k, id
							if r.changed == "destination" {
								edited, on = aDirectory, destination.ID
								between <- func() {}
							}
							between <- func() {
								if err := e.onItem(t.Context(), s.records, edited, on); err != nil {
									t.Errorf("the %s wasn't %s: %v", r.changed, e.name, err)
								}
							}
							before := s.recorded(t)
							var response *webtest.Response
							if r.operation == "rename" {
								response = s.rename(t, s.owner, k.path(id), k.firstVersion(), name+" again")
							} else {
								response = s.move(t, s.owner, k.path(id), k.firstVersion(), destination.ID)
							}
							status, events := http.StatusNoContent, r.events
							if c.guarded {
								status, events = r.status, 0
							}
							response.Expect(t, status)
							if len(between) != 0 {
								t.Fatalf("the %s never changed between the check and the commit", r.changed)
							}
							if got := s.recorded(t).events - before.events; got != events {
								t.Errorf("the %s left %d events, want %d", r.operation, got, events)
							}
							placed := s.placement(t, k, id)
							if done := placed.parentID == destination.ID || placed.name == name+" again"; done == c.guarded {
								t.Errorf("the %s is at %+v, want the %s made: %v", k.name, placed, r.operation, !c.guarded)
							}
						})
					}
				}
			}
		})
	}
}

func TestAMoveCountsWhatItsDirectoryHoldsAgainstTheLevelLimit(t *testing.T) {
	t.Parallel()
	const height = 2
	s := serveTree(t, direct)
	s.addArchive(t)
	chain := []string{s.id("/")}
	for level := range levelCap {
		chain = append(chain, s.mustCreate(t, s.owner, aDirectory.path(chain[level]), aDirectory, fmt.Sprintf("level %d", level+1)))
	}
	moved := s.mustCreate(t, s.owner, s.paths["/archive"], aDirectory, "tall")
	s.mustCreate(t, s.owner, aDirectory.path(moved), aDirectory, "shallow branch")
	deep := moved
	for level := range height {
		deep = s.mustCreate(t, s.owner, aDirectory.path(deep), aDirectory, fmt.Sprintf("branch %d", level+1))
	}
	plan := s.mustCreate(t, s.owner, aDirectory.path(deep), aFile, "plan.md")

	before := s.state(t)
	for _, level := range []int{levelCap - height, levelCap} {
		if p := s.move(t, s.owner, aDirectory.path(moved), firstVersion, chain[level]).Problem(t, http.StatusConflict); p.Detail != tooDeepDetail {
			t.Errorf("into level %d: the refusal says %q, want that a directory is too deep", level, p.Detail)
		}
	}
	s.expectState(t, before)

	expectVersion(t, s.move(t, s.owner, aDirectory.path(moved), firstVersion, chain[levelCap-height-1]), firstVersion+1)
	if level, err := s.records.Level(t.Context(), s.records.DB(), deep); err != nil || level != levelCap {
		t.Errorf("the deepest directory is at level %d, %v, want %d", level, err, levelCap)
	}
	s.as(t, s.viewer, aFile.path(plan)).Expect(t, http.StatusOK)
	s.expectNoDirectoryBelow(t, aDirectory.path(deep))
	expectVersion(t, s.move(t, s.owner, aFile.path(plan), firstFileVersion, chain[levelCap]), firstFileVersion+1)
	expectVersion(t, s.rename(t, s.owner, aDirectory.path(chain[levelCap]), firstVersion, "the deepest"), firstVersion+1)
}

type unlocked struct{ *tree.Service }

func (unlocked) LockTree(context.Context, *sqlate.Tx) error { return nil }

func (unlocked) MoveDirectory(ctx context.Context, tx *sqlate.Tx, from tree.Placement, parentID, name string) (blobfs.Directory, error) {
	blobs, err := openBlobs(nil)
	if err != nil {
		return blobfs.Directory{}, err
	}
	return blobs.Directories.Move(ctx, tx, from.ID, data.DirectoryMove{ParentID: parentID, Name: name, Version: from.Version})
}

func heldAtCommit(holds <-chan func() error) func(*service.App) {
	return func(a *service.App) {
		n := a.Nodes()
		a.Graph().Replace(n.Recorder, func(s *graph.Scope) (*changes.Recorder, error) {
			return event.NewRecorder(heldSink{s.Use(n.Outbox).Sink(), func() error {
				select {
				case hold := <-holds:
					return hold()
				default:
					return nil
				}
			}}, "integration", event.Options{}), nil
		})
	}
}

type contender struct {
	name string
	send func(t *testing.T, s *servedTree, requests running) *webtest.Response
	done int
}

func TestRacingChangesNeverPassTheLevelLimitTogether(t *testing.T) {
	t.Parallel()
	const limit = 3
	deepening := contender{"a move of the directory above", func(t *testing.T, s *servedTree, requests running) *webtest.Response {
		return requests.move(t, s.owner, s.paths["/top"], firstVersion, s.id("/projects"))
	}, http.StatusNoContent}
	creating := contender{"a create", func(t *testing.T, s *servedTree, requests running) *webtest.Response {
		return requests.create(t, s.owner, s.paths["/top/middle"], aDirectory, "bottom")
	}, http.StatusCreated}
	adding := contender{"a move into it", func(t *testing.T, s *servedTree, requests running) *webtest.Response {
		return requests.move(t, s.owner, s.paths["/archive"], firstVersion, s.id("/top/middle"))
	}, http.StatusNoContent}

	for _, c := range []struct {
		name    string
		over    func(*tree.Service) changes.Tree
		locked  bool
		deepest int
	}{
		{"locked", func(records *tree.Service) changes.Tree { return records }, true, limit},
		{"without the lock", func(records *tree.Service) changes.Tree { return unlocked{records} }, false, limit + 1},
	} {
		for _, r := range []struct{ first, second contender }{
			{deepening, creating}, {creating, deepening}, {deepening, adding}, {adding, deepening},
		} {
			t.Run(fmt.Sprintf("%s, %s then %s", c.name, r.first.name, r.second.name), func(t *testing.T) {
				t.Parallel()
				holds := make(chan func() error, 1)
				s := serveTree(t, direct, changesOver(c.over, changes.Options{LevelLimit: limit}), heldAtCommit(holds))
				s.addArchive(t)
				top := s.addDirectory(t, "/top", "top", access.Resource{Type: "directory", ID: blobfs.RootID}, false)
				s.addDirectory(t, "/top/middle", "middle", top, false)

				send := func(c contender) <-chan *webtest.Response {
					answered, requests := make(chan *webtest.Response, 1), running{Client: webtest.NewClient(s.base)}
					go func() { answered <- c.send(t, s, requests) }()
					return answered
				}
				committing := newGate(t)
				holds <- committing.hold
				first := send(r.first)
				receive(t, r.first.name+" before its commit", committing.arrived)
				second := send(r.second)
				processtest.WaitFor(t, r.second.name+" to finish or wait for the first", func() bool {
					return len(second) > 0 || lockAwaited(t.Context(), t, s.pool)
				})
				if waited := len(second) == 0; waited != c.locked {
					t.Errorf("%s waited: %v, want %v", r.second.name, waited, c.locked)
				}
				committing.release()

				receive(t, "answer to "+r.first.name, first).Expect(t, r.first.done)
				answer := receive(t, "answer to "+r.second.name, second)
				if c.locked {
					if p := answer.Problem(t, http.StatusConflict); p.Detail != tooDeepDetail {
						t.Errorf("%s is refused as %q, want that a directory is too deep", r.second.name, p.Detail)
					}
				} else {
					answer.Expect(t, r.second.done)
				}
				if deepest, err := s.records.Height(t.Context(), s.records.DB(), blobfs.RootID, changes.MaxLevelLimit); err != nil || deepest != c.deepest {
					t.Errorf("the tree is %d levels deep, %v, want %d", deepest, err, c.deepest)
				}
			})
		}
	}
}

type resent struct {
	writer access.Writer
	write  access.Write
}

func (r resent) Apply(ctx context.Context, _ accesspg.Change) (string, error) {
	return r.writer.Write(ctx, r.write)
}

func (r resent) Handle(ctx context.Context, _ event.Event) error {
	_, err := r.writer.Write(ctx, r.write)
	return err
}

func (resent) HandleBound() time.Duration { return 0 }

type capturingWriter struct {
	access.Writer
	taken *[]access.Write
}

func (w capturingWriter) Write(ctx context.Context, write access.Write) (string, error) {
	*w.taken = append(*w.taken, write)
	return w.Writer.Write(ctx, write)
}

func TestAnEarlierEventReplayedAfterAMoveLeavesTheLatestDirectoryAlone(t *testing.T) {
	t.Parallel()
	for _, k := range kinds {
		for _, replayed := range []struct {
			name  string
			event int
		}{{"a create", 0}, {"an earlier move", 1}} {
			for _, c := range []struct {
				name      string
				replay    func(s *subject, recorded access.Write) applier
				converges bool
			}{
				{"from the record", func(s *subject, _ access.Write) applier { return s.applier(provider) }, true},
				{"as recorded", func(_ *subject, recorded access.Write) applier { return resent{provider, recorded} }, false},
			} {
				t.Run(fmt.Sprintf("%s of a %s, %s", replayed.name, k.name, c.name), func(t *testing.T) {
					t.Parallel()
					s := newSubject(t)
					var taken []access.Write
					service := s.service(s.applier(capturingWriter{provider, &taken}))
					var places []string
					for _, name := range []string{"second", "latest"} {
						d, _, err := service.CreateDirectory(t.Context(), blobfs.RootID, firstVersion, name)
						if err != nil {
							t.Fatal(err)
						}
						places = append(places, d.ID)
					}
					setup := len(taken)
					item := access.Resource{Type: k.name}
					var err error
					if k.name == aFile.name {
						var f blobfs.File
						f, _, err = service.CreateFile(t.Context(), s.above.ObjectId, firstVersion, "replayed", "text/plain")
						item.ID = f.ID
					} else {
						var d blobfs.Directory
						d, _, err = service.CreateDirectory(t.Context(), s.above.ObjectId, firstVersion, "replayed")
						item.ID = d.ID
					}
					version := k.firstVersion()
					for _, place := range places {
						if err != nil {
							t.Fatal(err)
						}
						version, _, err = service.Move(t.Context(), item, version, place, firstVersion)
					}
					if err != nil {
						t.Fatal(err)
					}
					s.expectPass(s.applier(provider))
					latest := k.links(places[1], false)
					expectRelations(t, k.ref(item.ID), latest)

					if _, err := s.pool.ExecContext(t.Context(), `UPDATE messaging_outbox SET published_at = NULL
						WHERE seq = (SELECT seq FROM messaging_outbox ORDER BY seq OFFSET $1 LIMIT 1)`, setup+replayed.event); err != nil {
						t.Fatal(err)
					}
					if rows := s.rows(); rows.pending != 1 {
						t.Fatalf("the outbox holds %+v, want the replayed event pending", rows)
					}
					s.expectPass(c.replay(s, taken[setup+replayed.event]))
					if converged := maps.Equal(relationsOf(t, k.ref(item.ID)), latest); converged != c.converges {
						t.Errorf("SpiceDB holds %v; linked to the latest directory alone: %v, want %v", relationsOf(t, k.ref(item.ID)), converged, c.converges)
					}
				})
			}
		}
	}
}
