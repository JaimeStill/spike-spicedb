//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/blobfs/data"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/go-web-sdk/webtest"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/service"
)

type kind struct {
	name       string
	collection string
	operations map[string]string
	ref        func(id string) *v1.ObjectReference
}

var (
	aDirectory = kind{"directory", "directories", directoryOperations, directory}
	aFile      = kind{"file", "files", fileOperations, file}
	kinds      = []kind{aDirectory, aFile}
)

func (k kind) body(name string) map[string]any {
	if k.name == aFile.name {
		return map[string]any{"name": name, "type": "text/markdown"}
	}
	return map[string]any{"name": name}
}

func (k kind) record(id, parentID, name string) map[string]any {
	if k.name == aFile.name {
		return map[string]any{"id": id, "parent_id": parentID, "name": name, "type": "text/markdown", "size": 0.0}
	}
	return map[string]any{"id": id, "parent_id": parentID, "name": name, "restricted": false}
}

func (s running) create(t *testing.T, caller, parent string, k kind, name string) *webtest.Response {
	t.Helper()
	return s.Post(t, parent+"/"+k.collection, k.body(name), webtest.Header{Name: identity.Header, Value: caller})
}

func (s *servedTree) mustCreate(t *testing.T, caller, parent string, k kind, name string) string {
	t.Helper()
	response := s.create(t, caller, parent, k, name)
	id, _ := webtest.Decode[map[string]any](t, response, http.StatusCreated)["id"].(string)
	return id
}

type recorded struct {
	directories, files, events int
}

func (s *servedTree) recorded(t *testing.T) recorded {
	t.Helper()
	var r recorded
	if err := s.pool.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM blobfs_directory),
		(SELECT count(*) FROM blobfs_file), (SELECT count(*) FROM messaging_outbox)`).Scan(&r.directories, &r.files, &r.events); err != nil {
		t.Fatal(err)
	}
	return r
}

func (s *servedTree) expectRecorded(t *testing.T, want recorded) {
	t.Helper()
	if got := s.recorded(t); got != want {
		t.Errorf("PostgreSQL holds %+v, want %+v", got, want)
	}
}

func relationsOf(t *testing.T, item *v1.ObjectReference) map[string]string {
	t.Helper()
	stream, err := client.ReadRelationships(t.Context(), &v1.ReadRelationshipsRequest{
		Consistency:        &v1.Consistency{Requirement: &v1.Consistency_FullyConsistent{FullyConsistent: true}},
		RelationshipFilter: &v1.RelationshipFilter{ResourceType: item.ObjectType, OptionalResourceId: item.ObjectId},
	})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return found
		}
		if err != nil {
			t.Fatal(err)
		}
		subject := response.Relationship.Subject.Object
		found[response.Relationship.Relation] += subject.ObjectType + ":" + subject.ObjectId
	}
}

type member struct {
	name, id string
	gives    []string
}

func TestTheServiceCreatesDirectoriesAndFiles(t *testing.T) {
	t.Parallel()
	const forbidden, missing = http.StatusForbidden, http.StatusNotFound
	s := serveTree(t, direct)
	above := map[string]string{"viewer": s.viewer, "editor": newID(), "owner": s.owner}
	own := map[string]string{"viewer": s.insider, "editor": newID(), "owner": newID()}
	grant := func(path string, holders map[string]string) {
		for relation, id := range holders {
			s.grant(t, access.Touch, access.Resource{Type: "directory", ID: s.id(path)}, relation, access.Subject{Type: "user", ID: id})
		}
	}
	grant("/", above)
	grant("/payroll", own)
	s.paths["a missing directory"] = "/api/directories/" + newID()
	s.paths["a malformed id"] = "/api/directories/payroll"
	s.addDirectory(t, "a directory being deleted", "closing", access.Resource{Type: "directory", ID: blobfs.RootID}, false)
	if _, err := s.pool.ExecContext(t.Context(), "UPDATE blobfs_directory SET status = 'deleting' WHERE id = $1", s.id("a directory being deleted")); err != nil {
		t.Fatal(err)
	}

	before := s.recorded(t)
	for _, k := range kinds {
		for _, c := range []struct {
			name, caller, path string
			want               int
		}{
			{"the root's viewer", above["viewer"], "/projects", forbidden},
			{"the root's viewer", above["viewer"], "/", forbidden},
			{"the root's viewer", above["viewer"], "/payroll", missing},
			{"the root's editor", above["editor"], "/payroll", missing},
			{"the root's owner", above["owner"], "/payroll", forbidden},
			{"the root's owner", above["owner"], "/payroll/payslips", forbidden},
			{"the restricted directory's viewer", own["viewer"], "/payroll", forbidden},
			{"the restricted directory's viewer", own["viewer"], "/payroll/payslips", forbidden},
			{"the restricted directory's owner", own["owner"], "/projects", missing},
			{"a stranger", s.stranger, "/projects", missing},
			{"a stranger", s.stranger, "/payroll", missing},
			{"the root's owner", above["owner"], "a missing directory", missing},
			{"the root's owner", above["owner"], "a directory being deleted", missing},
			{"the root's owner", above["owner"], "a malformed id", http.StatusBadRequest},
		} {
			t.Run(fmt.Sprintf("%s may not create a %s in %s", c.name, k.name, c.path), func(t *testing.T) {
				_ = s.create(t, c.caller, s.paths[c.path], k, "refused").Problem(t, c.want)
			})
		}
	}
	t.Run("a refusal records nothing", func(t *testing.T) { s.expectRecorded(t, before) })

	everyone := func(restricted bool) []member {
		members := []member{{"a stranger", s.stranger, nil}}
		for relation, id := range above {
			gives := grants[relation]
			if restricted {
				gives = slices.DeleteFunc(slices.Clone(gives), func(base string) bool { return base != "manage" })
			}
			members = append(members, member{"the root's " + relation, id, gives})
		}
		for relation, id := range own {
			var gives []string
			if restricted {
				gives = grants[relation]
			}
			members = append(members, member{"the restricted directory's " + relation, id, gives})
		}
		return members
	}
	for _, k := range kinds {
		for _, c := range []struct {
			name, caller, path string
			restricted         bool
		}{
			{"the root's editor", above["editor"], "/", false},
			{"the root's editor", above["editor"], "/projects", false},
			{"the root's owner", above["owner"], "/projects", false},
			{"the restricted directory's editor", own["editor"], "/payroll", true},
			{"the restricted directory's owner", own["owner"], "/payroll/payslips", true},
		} {
			t.Run(fmt.Sprintf("%s creates a %s in %s", c.name, k.name, c.path), func(t *testing.T) {
				name := c.name + "'s " + k.name
				response := s.create(t, c.caller, s.paths[c.path], k, name)
				got := webtest.Decode[map[string]any](t, response, http.StatusCreated)
				id, _ := got["id"].(string)
				location := "/api/" + k.collection + "/" + id
				if at, etag := response.Header.Get("Location"), response.Header.Get("ETag"); at != location || etag != fmt.Sprintf(`"%v"`, got["version"]) {
					t.Errorf("Location %s and ETag %s, want %s and version %v", at, etag, location, got["version"])
				}
				if opened := webtest.Decode[map[string]any](t, s.as(t, c.caller, location), http.StatusOK); !maps.Equal(opened, got) {
					t.Errorf("creating answered %v and opening %v", got, opened)
				}
				delete(got, "version")
				if want := k.record(id, s.id(c.path), name); !maps.Equal(got, want) {
					t.Errorf("the record is %v, want %v", got, want)
				}
				if n := s.eventsAbout(t, id); n != 1 {
					t.Errorf("the create recorded %d events, want 1", n)
				}

				links := map[string]string{"parent": "directory:" + s.id(c.path)}
				if k.name == aDirectory.name {
					links["access_parent"] = links["parent"]
				}
				if got := relationsOf(t, k.ref(id)); !maps.Equal(got, links) {
					t.Errorf("SpiceDB holds %v, want %v alone", got, links)
				}

				token := write(t, relate(directory(blobfs.RootID), "viewer", user(newID())))
				for _, m := range everyone(c.restricted) {
					for operation, base := range k.operations {
						want := refused
						if slices.Contains(m.gives, base) {
							want = allowed
						}
						expect(t, token, party{m.name, user(m.id)}, operation, want, k.ref(id))
					}
				}
			})
		}
	}
}

func TestTheServiceRefusesATakenName(t *testing.T) {
	t.Parallel()
	s := serveTree(t, direct)
	for i, k := range kinds {
		other := kinds[1-i]
		t.Run(k.name, func(t *testing.T) {
			name := "taken by a " + k.name
			id := s.mustCreate(t, s.owner, s.paths["/projects"], k, name)
			before := s.recorded(t)
			_ = s.create(t, s.owner, s.paths["/projects"], k, name).Problem(t, http.StatusConflict)
			if _, err := s.pool.ExecContext(t.Context(), "UPDATE blobfs_"+k.name+" SET status = 'deleting' WHERE id = $1", id); err != nil {
				t.Fatal(err)
			}
			_ = s.create(t, s.owner, s.paths["/projects"], k, name).Problem(t, http.StatusConflict)
			s.expectRecorded(t, before)
			s.mustCreate(t, s.owner, s.paths["/projects"], other, name)
			s.mustCreate(t, s.owner, s.paths["/"], k, name)
		})
	}
}

func TestTheServiceCreatesNothingWhenItCannotCheck(t *testing.T) {
	t.Parallel()
	var spice *processtest.Forwarder
	s := serveTree(t, func(endpoint string) string {
		spice = processtest.Forward(t, endpoint)
		return spice.Addr()
	})
	before := s.recorded(t)
	spice.Sever()
	for _, k := range kinds {
		p := s.create(t, s.owner, s.paths["/projects"], k, "unchecked").Problem(t, http.StatusServiceUnavailable)
		if p.Type != web.ProblemTypeBlank || p.Extras["id"] != nil {
			t.Errorf("a %s: %+v, want a problem of no type that names no item", k.name, p)
		}
	}
	s.expectRecorded(t, before)
}

func TestTheServicesRelayAppliesACreateSpiceDBMissed(t *testing.T) {
	t.Parallel()
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			var spice *processtest.Forwarder
			s := serveTree(t, func(endpoint string) string {
				spice = processtest.Forward(t, endpoint)
				return spice.Addr()
			})
			p := s.sendAsSpiceDBFails(t, spice, "/projects", "create", func(requests running) *webtest.Response {
				return requests.create(t, s.owner, s.paths["/projects"], k, "missed")
			})
			id, _ := p.Extras["id"].(string)
			if p.Type != items.NotAppliedType || s.eventsAbout(t, id) != 1 {
				t.Fatalf("%+v with %d events about %q, want %s about an item with one", p, s.eventsAbout(t, id), id, items.NotAppliedType)
			}
			if got := relationsOf(t, k.ref(id)); len(got) != 0 {
				t.Errorf("SpiceDB holds %v before the relay applies the create, want nothing", got)
			}

			spice.Restore(t)
			processtest.WaitFor(t, "a check to be answered once SpiceDB is back", func() bool {
				return s.as(t, s.owner, s.paths["/projects"]).Status == http.StatusOK
			})
			s.change(t, s.owner, "/payroll", "unrestrict").Expect(t, http.StatusNoContent)
			processtest.WaitFor(t, "the relay to apply the create", func() bool {
				return s.as(t, s.viewer, "/api/"+k.collection+"/"+id).Status == http.StatusOK
			})
			processtest.WaitFor(t, "the relay to apply the change behind the create", func() bool {
				return s.unpublishedEvents(t) == 0
			})
		})
	}
}

func TestTheServiceRefusesACreateInADirectoryThatChangedSinceItsCheck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		substitutes []func(*service.App)
		edits       []edit
		status      int
		created     int
	}{
		{"guarded", nil, []edit{renaming, moving, marking}, http.StatusConflict, 0},
		{"without the guard", []func(*service.App){withoutTheGuard}, []edit{renaming, moving}, http.StatusCreated, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			between := make(chan func(), 1)
			s := serveTree(t, direct, append(slices.Clone(c.substitutes), interruptedBy(between))...)
			projects := access.Resource{Type: "directory", ID: s.id("/projects")}
			for _, k := range kinds {
				for _, e := range c.edits {
					t.Run("a "+k.name+" in a directory "+e.name, func(t *testing.T) {
						path := "for a " + k.name + " " + e.name
						parent := s.addDirectory(t, path, path, projects, false)
						before := s.recorded(t)
						between <- func() {
							if err := e.on(t.Context(), s.records, parent.ID); err != nil {
								t.Errorf("the directory wasn't %s: %v", e.name, err)
							}
						}
						s.create(t, s.owner, s.paths[path], k, "raced").Expect(t, c.status)
						if len(between) != 0 {
							t.Fatal("the directory never changed between the check and the commit")
						}
						after := s.recorded(t)
						if items, events := after.directories+after.files-before.directories-before.files, after.events-before.events; items != c.created || events != c.created {
							t.Errorf("the create left %d items and %d events, want %d of each", items, events, c.created)
						}
					})
				}
			}
		})
	}
}

const tooDeepDetail = "a directory would be below the level limit"

func (s *servedTree) expectNoDirectoryBelow(t *testing.T, parent string) {
	t.Helper()
	before := s.recorded(t)
	p := s.create(t, s.owner, parent, aDirectory, "too deep").Problem(t, http.StatusConflict)
	if p.Detail != tooDeepDetail {
		t.Errorf("the refusal says %q, want that the directory is too deep", p.Detail)
	}
	s.expectRecorded(t, before)
}

func TestTheServiceRefusesA33rdLevel(t *testing.T) {
	t.Parallel()
	s := serveTree(t, direct)
	deepest := s.paths["/"]
	for level := range levelCap {
		deepest = "/api/directories/" + s.mustCreate(t, s.owner, deepest, aDirectory, fmt.Sprintf("level %d", level+1))
	}
	s.expectNoDirectoryBelow(t, deepest)
	plan := s.mustCreate(t, s.owner, deepest, aFile, "plan.md")
	s.as(t, s.viewer, "/api/files/"+plan).Expect(t, http.StatusOK)
}

func TestTheServiceTakesALowerLevelLimit(t *testing.T) {
	t.Parallel()
	stores, pool := createDatabase(t)
	_, over := launchService(t, stores, "SPIKE_LEVEL_LIMIT=2")
	s := plantTree(t, over, pool)
	second := "/api/directories/" + s.mustCreate(t, s.owner, s.paths["/projects"], aDirectory, "level 2")
	s.expectNoDirectoryBelow(t, second)
	s.mustCreate(t, s.owner, second, aFile, "plan.md")

	third, err := s.records.EnsureDirectory(t.Context(), s.id("/projects"), "level 2 already")
	if err != nil {
		t.Fatal(err)
	}
	deeper := s.addDirectory(t, "deeper", "level 3", access.Resource{Type: "directory", ID: third.ID}, false)
	write(t, inheriting(directory(third.ID), directory(s.id("/projects")))...)
	s.expectNoDirectoryBelow(t, "/api/directories/"+deeper.ID)
	s.mustCreate(t, s.owner, "/api/directories/"+deeper.ID, aFile, "plan.md")
}

func TestADirectoryCreateWaitsForAMoveAndAFileCreateDoesNot(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind
		waits bool
	}{{aDirectory, true}, {aFile, false}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := serveTree(t, direct)
			s.addDirectory(t, "elsewhere", "elsewhere", access.Resource{Type: "directory", ID: blobfs.RootID}, false)
			moved := newGate(t)
			held := edit{moving.name, func(ctx context.Context, blobs *data.Store, tx *sqlate.Tx, d blobfs.Directory) error {
				if err := moving.run(ctx, blobs, tx, d); err != nil {
					return err
				}
				return moved.hold()
			}, nil}
			edited := make(chan error, 1)
			go func() { edited <- held.on(t.Context(), s.records, s.id("elsewhere")) }()
			receive(t, "move before its commit", moved.arrived)

			answered := make(chan *webtest.Response, 1)
			requests := running{Client: webtest.NewClient(s.base)}
			go func() { answered <- requests.create(t, s.owner, s.paths["/projects"], c.kind, "beside a move") }()
			processtest.WaitFor(t, "the create to finish or wait for the move", func() bool {
				return len(answered) > 0 || lockAwaited(t.Context(), t, s.pool)
			})
			if waited := len(answered) == 0; waited != c.waits {
				t.Errorf("the create waited: %v, want %v", waited, c.waits)
			}
			moved.release()
			if err := receive(t, "move", edited); err != nil {
				t.Errorf("the move: %v", err)
			}
			receive(t, "answer to the create", answered).Expect(t, http.StatusCreated)
		})
	}
}

func TestACreateThatCannotRecordItsEventLeavesNoItem(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	cause := errors.New("the event was refused")
	failing := s.serviceHolding(s.applier(provider), func() error { return cause })
	for name, run := range map[string]func(*changes.Service) error{
		"directory": func(c *changes.Service) error {
			_, _, err := c.CreateDirectory(t.Context(), s.below.ObjectId, firstVersion, "unrecorded")
			return err
		},
		"file": func(c *changes.Service) error {
			_, _, err := c.CreateFile(t.Context(), s.below.ObjectId, firstVersion, "unrecorded", "text/plain")
			return err
		},
	} {
		if err := run(failing); !errors.Is(err, cause) {
			t.Errorf("a %s: %v, want %v", name, err, cause)
		}
		var found int
		if err := s.pool.QueryRowContext(t.Context(), "SELECT count(*) FROM blobfs_"+name+" WHERE name = 'unrecorded'").Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found != 0 {
			t.Errorf("a %s whose event was refused is there", name)
		}
		s.expectEvents()
		if err := run(s.service(s.applier(provider))); err != nil {
			t.Errorf("a %s once its event is taken: %v", name, err)
		}
		s.expectPass(s.applier(provider))
		if _, err := s.pool.ExecContext(t.Context(), "DELETE FROM messaging_outbox"); err != nil {
			t.Fatal(err)
		}
	}
}
