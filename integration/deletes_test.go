//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-database/postgres"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/sweeper"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

func naming(t *testing.T, item *v1.ObjectReference) []string {
	t.Helper()
	found := []string{}
	for _, filter := range []*v1.RelationshipFilter{
		{ResourceType: item.ObjectType, OptionalResourceId: item.ObjectId},
		{OptionalSubjectFilter: &v1.SubjectFilter{SubjectType: item.ObjectType, OptionalSubjectId: item.ObjectId}},
	} {
		stream, err := client.ReadRelationships(t.Context(), &v1.ReadRelationshipsRequest{
			Consistency:        &v1.Consistency{Requirement: &v1.Consistency_FullyConsistent{FullyConsistent: true}},
			RelationshipFilter: filter,
		})
		if err != nil {
			t.Fatal(err)
		}
		for {
			response, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			r := response.Relationship
			found = append(found, fmt.Sprintf("%s:%s#%s@%s:%s", r.Resource.ObjectType, r.Resource.ObjectId, r.Relation, r.Subject.Object.ObjectType, r.Subject.Object.ObjectId))
		}
	}
	return found
}

func expectUnnamed(t *testing.T, items ...*v1.ObjectReference) {
	t.Helper()
	for _, item := range items {
		if found := naming(t, item); len(found) != 0 {
			t.Errorf("SpiceDB still names the deleted %s in %v", item.ObjectType, found)
		}
	}
}

func rowOf(t *testing.T, pool *sql.DB, item *v1.ObjectReference) (status string) {
	t.Helper()
	err := pool.QueryRowContext(t.Context(), "SELECT status FROM blobfs_"+item.ObjectType+" WHERE id = $1", item.ObjectId).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return status
}

func age(t *testing.T, pool *sql.DB, items ...*v1.ObjectReference) {
	t.Helper()
	for _, item := range items {
		if _, err := pool.ExecContext(t.Context(), "UPDATE blobfs_file SET updated_at = now() - interval '61 seconds' WHERE id = $1", item.ObjectId); err != nil {
			t.Fatal(err)
		}
	}
}

type clearingWriter struct {
	access.Writer
	before func(access.Resource) error
}

func (w clearingWriter) Clear(ctx context.Context, object access.Resource) (string, error) {
	if err := w.before(object); err != nil {
		return "", err
	}
	return w.Writer.Clear(ctx, object)
}

func refusingToClear(item access.Resource) error {
	return fmt.Errorf("SpiceDB refuses to clear %s", item.ID)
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

func (s *subject) grantedFile(service *changes.Service, name string) (*v1.ObjectReference, access.Subject) {
	s.t.Helper()
	created, _, err := service.CreateFile(s.t.Context(), s.above.ObjectId, firstVersion, name, "text/plain")
	if err != nil {
		s.t.Fatal(err)
	}
	viewer := userSubject(newID())
	if _, err := service.ChangeGrant(s.t.Context(), entryFor(access.Resource{Type: "file", ID: created.ID}, viewer, "viewer"), firstFileVersion); err != nil {
		s.t.Fatal(err)
	}
	return file(created.ID), viewer
}

func entryFor(on access.Resource, holder access.Subject, role sharing.Role) sharing.Entry {
	return sharing.Entry{On: on, Holder: holder, Role: role, By: "olivia"}
}

func (s *subject) deletedFiles(n int) []*v1.ObjectReference {
	s.t.Helper()
	creating := s.service(s.applier(provider))
	deleting := s.service(s.applier(clearingWriter{provider, refusingToClear}))
	files := make([]*v1.ObjectReference, n)
	for i := range files {
		files[i], _ = s.grantedFile(creating, fmt.Sprintf("deleted %d", i))
		if err := deleting.DeleteFile(s.t.Context(), files[i].ObjectId, firstFileVersion); !errors.Is(err, changes.ErrNotCleared) {
			s.t.Fatalf("delete: %v, want ErrNotCleared", err)
		}
	}
	age(s.t, s.pool, files...)
	return files
}

func remaining(t *testing.T, pool *sql.DB, items []*v1.ObjectReference) int {
	t.Helper()
	n := 0
	for _, item := range items {
		if rowOf(t, pool, item) != "" {
			n++
		}
	}
	return n
}

func (s *subject) sweepItems(pool *sql.DB, clearer sweeper.Clearer, batch int, log io.Writer) *sweeper.Sweeper {
	s.t.Helper()
	return s.started(sweeper.New(sweeper.Dependencies{
		Pool: pool, Tree: s.records, Clearer: clearer, Logger: slog.New(slog.NewTextHandler(log, nil)),
	}, sweeper.Policy{Interval: time.Hour, Batch: batch, Age: time.Minute, Shutdown: failsafe}))
}

func (s *subject) sweepGroups(pool *sql.DB, clearer sweeper.Clearer, batch int, log io.Writer) *sweeper.Sweeper {
	s.t.Helper()
	return s.started(sweeper.NewGroups(sweeper.GroupDependencies{
		Pool: pool, Groups: s.known, Clearer: clearer, Logger: slog.New(slog.NewTextHandler(log, nil)),
	}, sweeper.Policy{Interval: time.Hour, Batch: batch, Age: groupAge, Shutdown: failsafe}))
}

func (s *subject) started(w *sweeper.Sweeper, err error) *sweeper.Sweeper {
	s.t.Helper()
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

type countingClearer struct {
	sweeper.Clearer
	answers func(error) error

	mu    sync.Mutex
	tried int
}

func (c *countingClearer) Clear(ctx context.Context, item access.Resource) (string, error) {
	c.mu.Lock()
	c.tried++
	c.mu.Unlock()
	token, err := c.Clearer.Clear(ctx, item)
	return token, c.answers(err)
}

func (c *countingClearer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tried
}

func asAnswered(err error) error { return err }

type unlockedClearer struct{ applier }

func (unlockedClearer) Clear(ctx context.Context, item access.Resource) (string, error) {
	return provider.Clear(ctx, item)
}

func TestAFilesCleanupWaitsForAnApplyAlreadyWriting(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		applier func(applier) changes.Applier
		waits   bool
	}{
		{"locked", func(a applier) changes.Applier { return a }, true},
		{"without the lock", func(a applier) changes.Applier { return unlockedClearer{a} }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			f, _ := s.grantedFile(s.service(s.applier(provider)), "contested")
			writing, late := newGate(t), userSubject(newID())
			granted := make(chan result, 1)
			go func() {
				token, err := s.service(s.applier(hookedWriter{provider, writing.hold})).ChangeGrant(
					t.Context(), entryFor(access.Resource{Type: "file", ID: f.ObjectId}, late, "editor"), firstFileVersion)
				granted <- result{token, err}
			}()
			receive(t, "grant in its SpiceDB write", writing.arrived)

			deleted := make(chan error, 1)
			go func() {
				deleted <- s.service(c.applier(s.applier(provider))).DeleteFile(t.Context(), f.ObjectId, firstFileVersion)
			}()
			s.await("delete finished or waiting for the apply", func(ctx context.Context) bool {
				return len(deleted) > 0 || s.waiting(ctx)
			})
			if waited := len(deleted) == 0; waited != c.waits {
				t.Errorf("the cleanup waited: %v, want %v", waited, c.waits)
			}
			if status := rowOf(t, s.pool, f); c.waits && status != string(blobfs.StatusDeleting) {
				t.Errorf("the file is %q as its cleanup waits, want it deleted already", status)
			}
			writing.release()
			if got := receive(t, "grant", granted); got.err != nil {
				t.Errorf("grant: %v", got.err)
			}
			if err := receive(t, "delete", deleted); err != nil {
				t.Errorf("delete: %v", err)
			}
			if cleared := len(naming(t, f)) == 0; cleared != c.waits {
				t.Errorf("SpiceDB names the file in %v, cleared %v, want %v", naming(t, f), cleared, c.waits)
			}
		})
	}
}

type forgetful struct{ *tree.Service }

func (f forgetful) Placement(ctx context.Context, session sqlate.Session, id string) (tree.Placement, error) {
	p, err := f.Service.Placement(ctx, session, id)
	p.Deleting = false
	return p, err
}

func (f forgetful) FilePlacement(ctx context.Context, session sqlate.Session, id string) (tree.Placement, error) {
	p, err := f.Service.FilePlacement(ctx, session, id)
	p.Deleting = false
	return p, err
}

func replayEvents(t *testing.T, pool *sql.DB) {
	t.Helper()
	if _, err := pool.ExecContext(t.Context(), "UPDATE messaging_outbox SET published_at = NULL"); err != nil {
		t.Fatal(err)
	}
}

func TestNoEarlierEventRestoresAnItemBeingDeleted(t *testing.T) {
	t.Parallel()
	for _, k := range kinds {
		for _, c := range []struct {
			name    string
			over    func(*tree.Service) changes.Tree
			returns bool
		}{
			{"from the record", func(records *tree.Service) changes.Tree { return records }, false},
			{"without reading that it is being deleted", func(records *tree.Service) changes.Tree { return forgetful{records} }, true},
		} {
			t.Run(k.name+", "+c.name, func(t *testing.T) {
				t.Parallel()
				s := newSubject(t)
				service := s.service(s.applier(provider))
				item, version := access.Resource{Type: k.name}, k.firstVersion()
				if k.name == aFile.name {
					created, _, err := service.CreateFile(t.Context(), s.above.ObjectId, firstVersion, "replayed", "text/plain")
					if err != nil {
						t.Fatal(err)
					}
					item.ID = created.ID
				} else {
					created, _, err := service.CreateDirectory(t.Context(), s.above.ObjectId, firstVersion, "replayed")
					if err != nil {
						t.Fatal(err)
					}
					item.ID = created.ID
				}
				if _, err := service.ChangeGrant(t.Context(), entryFor(item, userSubject(newID()), "owner"), version); err != nil {
					t.Fatal(err)
				}
				version, _, err := service.Move(t.Context(), item, version, s.below.ObjectId, firstVersion)
				if err != nil {
					t.Fatal(err)
				}
				if k.name == aDirectory.name {
					for _, run := range []func(context.Context, string, int64) (string, error){service.Restrict, service.Unrestrict} {
						if _, err := run(t.Context(), item.ID, version); err != nil {
							t.Fatal(err)
						}
					}
				}
				s.expectPass(s.applier(provider))
				ref := objectOf(item)
				if found := naming(t, ref); len(found) < 2 {
					t.Fatalf("SpiceDB names the %s in %v, want its link and its grant", k.name, found)
				}

				if err := marking.on(t.Context(), s.records, k, item.ID); err != nil {
					t.Fatal(err)
				}
				applying := s.applierOver(c.over(s.records), s.known, provider)
				if _, err := applying.Clear(t.Context(), item); err != nil {
					t.Fatal(err)
				}
				expectUnnamed(t, ref)

				replayEvents(t, s.pool)
				s.expectPass(applying)
				if returned := len(naming(t, ref)) != 0; returned != c.returns {
					t.Errorf("SpiceDB names the %s in %v after the replay, restored %v, want %v", k.name, naming(t, ref), returned, c.returns)
				}
				if c.returns {
					return
				}

				if _, err := s.pool.ExecContext(t.Context(), "DELETE FROM blobfs_"+k.name+" WHERE id = $1", item.ID); err != nil {
					t.Fatal(err)
				}
				replayEvents(t, s.pool)
				s.expectPass(applying)
				expectUnnamed(t, ref)
			})
		}
	}
}

func TestASweepFinishesWhatDeletesLeftOnAPoolOfThree(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	service := s.service(s.applier(provider))
	lone := s.deletedFiles(3)
	top, _, err := service.CreateDirectory(t.Context(), s.above.ObjectId, firstVersion, "top")
	if err != nil {
		t.Fatal(err)
	}
	inner, _, err := service.CreateDirectory(t.Context(), top.ID, firstVersion, "inner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Restrict(t.Context(), inner.ID, firstVersion); err != nil {
		t.Fatal(err)
	}
	branch := []*v1.ObjectReference{directory(top.ID), directory(inner.ID)}
	for i, parent := range []string{top.ID, inner.ID} {
		if _, err := service.ChangeGrant(t.Context(), entryFor(directoryResource(parent), userSubject(newID()), "editor"), firstVersion); err != nil {
			t.Fatal(err)
		}
		created, _, err := service.CreateFile(t.Context(), parent, firstVersion, fmt.Sprintf("file %d", i), "text/plain")
		if err != nil {
			t.Fatal(err)
		}
		branch = append(branch, file(created.ID))
	}
	kept, _ := s.grantedFile(service, "kept")
	if err := marking.on(t.Context(), s.records, aDirectory, top.ID); err != nil {
		t.Fatal(err)
	}

	everything := append(branch, lone...)
	s.pool.SetMaxOpenConns(3)
	s.sweepItems(s.pool, s.applier(provider), 2, t.Output())
	processtest.WaitFor(t, "one turn to remove every deleted item, two to a pass", func() bool { return remaining(t, s.pool, everything) == 0 })
	expectUnnamed(t, everything...)
	if found := naming(t, kept); len(found) != 2 || rowOf(t, s.pool, kept) != string(blobfs.StatusAvailable) {
		t.Errorf("a file no one deleted is named in %v, want its link and its grant", found)
	}
}

func severedProvider(t *testing.T) (*spicedb.Client, *processtest.Forwarder) {
	t.Helper()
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
	return through, spice
}

func TestASweepEndsWhenSpiceDBStopsAnsweringAndALaterOneFinishes(t *testing.T) {
	t.Parallel()
	const deleted = 5
	for _, c := range []struct {
		name    string
		answers func(error) error
		tried   int
	}{
		{"told that SpiceDB is unreachable", asAnswered, 1},
		{"told only that each item failed", func(err error) error {
			if err != nil {
				err = errors.New(err.Error())
			}
			return err
		}, deleted},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			files := s.deletedFiles(deleted)
			through, spice := severedProvider(t)

			log := &serviceLog{}
			clearer := &countingClearer{Clearer: s.applier(through), answers: c.answers}
			w := s.sweepItems(s.pool, clearer, 100, log)
			processtest.WaitFor(t, "the pass to be logged", func() bool { return log.String() != "" })
			if clearer.count() != c.tried || remaining(t, s.pool, files) != deleted {
				t.Errorf("the pass tried %d files and left %d, want %d and all %d", clearer.count(), remaining(t, s.pool, files), c.tried, deleted)
			}

			spice.Restore(t)
			processtest.WaitFor(t, "a later pass to finish every file", func() bool {
				w.Nudge()
				return remaining(t, s.pool, files) == 0
			})
			expectUnnamed(t, files...)
		})
	}
}

func TestASweepLeavesARefusedFileAndFinishesTheRest(t *testing.T) {
	t.Parallel()
	s := newSubject(t)
	files := s.deletedFiles(3)
	refused, clearings, log := files[1], &recordedClearings{}, &serviceLog{}
	clearings.refuse(refused.ObjectId)
	w := s.sweepItems(s.pool, s.applier(clearingWriter{provider, clearings.clear}), 100, log)
	processtest.WaitFor(t, "the pass to be logged", func() bool { return log.String() != "" })
	if remaining(t, s.pool, files) != 1 || rowOf(t, s.pool, refused) != string(blobfs.StatusDeleting) || len(naming(t, refused)) != 2 {
		t.Errorf("%d files remain, want the refused one alone, as it was", remaining(t, s.pool, files))
	}
	clearings.refuse("")
	w.Nudge()
	processtest.WaitFor(t, "the next pass to finish it", func() bool { return remaining(t, s.pool, files) == 0 })
	expectUnnamed(t, files...)
}

func (s *subject) secondPool() *sql.DB {
	s.t.Helper()
	cfg, err := settings.Load(task, database.Config{})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.pool.QueryRowContext(s.t.Context(), "SELECT current_database()").Scan(&cfg.Database.Name); err != nil {
		s.t.Fatal(err)
	}
	second, err := postgres.New(cfg.Database)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = second.Shutdown(context.Background()) })
	if err := second.Start(s.t.Context()); err != nil {
		s.t.Fatal(err)
	}
	return second.Conn()
}

func TestSweepersOfTwoInstancesTakeTurns(t *testing.T) {
	t.Parallel()
	const deleted = 3
	for _, c := range []struct {
		name  string
		left  func(s *subject) func() int
		sweep func(s *subject, pool *sql.DB, clearer sweeper.Clearer)
	}{
		{"items", func(s *subject) func() int {
			files := s.deletedFiles(deleted)
			return func() int { return remaining(s.t, s.pool, files) }
		}, func(s *subject, pool *sql.DB, clearer sweeper.Clearer) {
			s.sweepItems(pool, clearer, 100, s.t.Output())
		}},
		{"groups", func(s *subject) func() int {
			s.deletedGroups(deleted)
			ageGroups(s.t, s.pool)
			return func() int { return cleanupsDue(s.t, s.pool) }
		}, func(s *subject, pool *sql.DB, clearer sweeper.Clearer) {
			s.sweepGroups(pool, clearer, 100, s.t.Output())
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSubject(t)
			left := c.left(s)
			clearing := newGate(t)
			defer clearing.release()
			first := &countingClearer{Clearer: s.applier(clearingWriter{provider, func(access.Resource) error { return clearing.hold() }}), answers: asAnswered}
			second := &countingClearer{Clearer: s.applier(provider), answers: asAnswered}
			c.sweep(s, s.pool, first)
			receive(t, "first sweeper's clearing", clearing.arrived)

			c.sweep(s, s.secondPool(), second)
			processtest.WaitFor(t, "the second sweeper to ask for its turn", func() bool {
				var asked int
				if err := s.pool.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND pid <> pg_backend_pid() AND state = 'idle'
					AND query LIKE 'SELECT pg_try_advisory_lock%'`).Scan(&asked); err != nil {
					t.Fatal(err)
				}
				return asked == 2
			})
			clearing.release()
			processtest.WaitFor(t, "the first sweeper to finish", func() bool { return left() == 0 })
			if first.count() != deleted || second.count() != 0 {
				t.Errorf("the first cleared %d and the second %d, want %d and none", first.count(), second.count(), deleted)
			}
		})
	}
}
