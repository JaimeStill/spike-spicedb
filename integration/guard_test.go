//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/blobfs/data"
	blobfspg "github.com/standards-lab/blobfs/postgres"
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/query"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/service"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

type edit struct {
	name        string
	onDirectory func(ctx context.Context, blobs *data.Store, tx *sqlate.Tx, d blobfs.Directory) error
	onFile      func(ctx context.Context, blobs *data.Store, tx *sqlate.Tx, f blobfs.File) error
}

func relocate(to func(d blobfs.Directory) data.DirectoryMove) func(context.Context, *data.Store, *sqlate.Tx, blobfs.Directory) error {
	return func(ctx context.Context, blobs *data.Store, tx *sqlate.Tx, d blobfs.Directory) error {
		_, err := blobs.Directories.Move(ctx, tx, d.ID, to(d))
		return err
	}
}

func relocateFile(to func(f blobfs.File) data.FileMove) func(context.Context, *data.Store, *sqlate.Tx, blobfs.File) error {
	return func(ctx context.Context, blobs *data.Store, tx *sqlate.Tx, f blobfs.File) error {
		_, err := blobs.Files.Move(ctx, tx, f.ID, to(f))
		return err
	}
}

var (
	renaming = edit{"renamed", relocate(func(d blobfs.Directory) data.DirectoryMove {
		return data.DirectoryMove{ParentID: *d.ParentID, Name: d.Name + " renamed", Version: d.Version}
	}), relocateFile(func(f blobfs.File) data.FileMove {
		return data.FileMove{DirectoryID: f.DirectoryID, Name: f.Name + " renamed", Version: f.Version}
	})}
	moving = edit{"moved", relocate(func(d blobfs.Directory) data.DirectoryMove {
		return data.DirectoryMove{ParentID: blobfs.RootID, Name: d.Name + " moved", Version: d.Version}
	}), relocateFile(func(f blobfs.File) data.FileMove {
		return data.FileMove{DirectoryID: blobfs.RootID, Name: f.Name + " moved", Version: f.Version}
	})}
	marking = edit{"marked for deletion", func(ctx context.Context, blobs *data.Store, tx *sqlate.Tx, d blobfs.Directory) error {
		_, err := blobs.Directories.MarkDeleting(ctx, tx, d.ID, data.VersionOptions{Version: d.Version})
		return err
	}, func(ctx context.Context, blobs *data.Store, tx *sqlate.Tx, f blobfs.File) error {
		_, err := blobs.Files.Delete(ctx, tx, f.ID, data.VersionOptions{Version: f.Version})
		return err
	}}
)

func openBlobs(engine data.Engine) (*data.Store, error) {
	catalog, err := query.NewCatalog(sqlatepg.Patterns(), data.Patterns())
	if err != nil {
		return nil, err
	}
	return data.New(catalog, sqlatepg.Dialect{}, data.Options{Engine: engine})
}

func (e edit) on(ctx context.Context, records *tree.Service, k kind, id string) error {
	blobs, err := openBlobs(blobfspg.Engine)
	if err != nil {
		return err
	}
	_, err = sqlate.Transact(ctx, records.DB(), func(tx *sqlate.Tx) (struct{}, error) {
		if k.name == aFile.name {
			f, err := blobs.Files.Find(ctx, tx, id)
			if err != nil {
				return struct{}{}, err
			}
			return struct{}{}, e.onFile(ctx, blobs, tx, f)
		}
		d, err := blobs.Directories.Find(ctx, tx, id)
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, e.onDirectory(ctx, blobs, tx, d)
	}, nil)
	return err
}

type unguarded struct{ *tree.Service }

func (unguarded) Hold(context.Context, sqlate.Session, string, int64) error { return nil }

func (unguarded) HoldFile(context.Context, sqlate.Session, string, int64) error { return nil }

func (u unguarded) Placement(ctx context.Context, session sqlate.Session, id string) (tree.Placement, error) {
	p, err := u.Service.Placement(ctx, session, id)
	p.Version = firstVersion
	return p, err
}

func (u unguarded) FilePlacement(ctx context.Context, session sqlate.Session, id string) (tree.Placement, error) {
	p, err := u.Service.FilePlacement(ctx, session, id)
	p.Version = firstFileVersion
	return p, err
}

func (u unguarded) MoveDirectory(ctx context.Context, tx *sqlate.Tx, from tree.Placement, parentID, name string) (blobfs.Directory, error) {
	current, err := u.Service.Placement(ctx, tx, from.ID)
	if err != nil {
		return blobfs.Directory{}, err
	}
	return u.Service.MoveDirectory(ctx, tx, current, parentID, name)
}

func (u unguarded) MoveFile(ctx context.Context, session sqlate.Session, from tree.Placement, directoryID, name string) (blobfs.File, error) {
	current, err := u.Service.FilePlacement(ctx, session, from.ID)
	if err != nil {
		return blobfs.File{}, err
	}
	return u.Service.MoveFile(ctx, session, current, directoryID, name)
}

type comparing struct{ *tree.Service }

func (c comparing) Hold(ctx context.Context, _ sqlate.Session, id string, version int64) error {
	d, err := c.Directory(ctx, id)
	if err == nil && d.Version != version {
		err = tree.ErrStale
	}
	return err
}

func (c comparing) HoldFile(ctx context.Context, _ sqlate.Session, id string, version int64) error {
	f, err := c.FilePlacement(ctx, c.DB(), id)
	if err == nil && f.Version != version {
		err = tree.ErrStale
	}
	return err
}

type interruptedReader struct {
	access.Reader
	between <-chan func()
}

func (r interruptedReader) Evaluate(ctx context.Context, freshness access.Freshness, e access.Evaluation) (bool, error) {
	allowed, err := r.Reader.Evaluate(ctx, freshness, e)
	select {
	case interrupt := <-r.between:
		interrupt()
	default:
	}
	return allowed, err
}

func interruptedBy(between <-chan func()) func(*service.App) {
	return func(a *service.App) {
		a.Graph().Replace(a.Nodes().Authority, func(s *graph.Scope) (*access.Authority, error) {
			return access.New(interruptedReader{s.Use(a.Nodes().AccessProvider), between}), nil
		})
	}
}

func changesOver(over func(*tree.Service) changes.Tree, opts changes.Options) func(*service.App) {
	return changesWith(func(records *tree.Service, d *changes.Dependencies) { d.Tree = over(records) }, opts)
}

func changesWith(replace func(*tree.Service, *changes.Dependencies), opts changes.Options) func(*service.App) {
	return func(a *service.App) {
		n := a.Nodes()
		a.Graph().Replace(n.Changes, func(s *graph.Scope) (*changes.Service, error) {
			records := s.Use(n.Tree)
			d := changes.Dependencies{
				DB: records.DB(), Tree: records, Groups: s.Use(n.Groups), Grants: s.Use(n.Sharing),
				Recorder: s.Use(n.Recorder), Applier: s.Use(n.Applier),
			}
			replace(records, &d)
			return changes.New(d, opts), nil
		})
	}
}

var withoutTheGuard = changesOver(func(records *tree.Service) changes.Tree { return unguarded{records} }, changes.Options{})

func TestTheServiceRefusesAChangeToADirectoryThatChangedSinceItsCheck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		substitutes []func(*service.App)
		status      int
		recorded    bool
	}{
		{"guarded", nil, http.StatusConflict, false},
		{"without the guard", []func(*service.App){withoutTheGuard}, http.StatusNoContent, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			between := make(chan func(), 1)
			s := serveTree(t, append(slices.Clone(c.substitutes), interruptedBy(between))...)
			projects := directoryResource(s.id("/projects"))
			for _, operation := range []string{"restrict", "unrestrict"} {
				for _, e := range []edit{renaming, moving, marking} {
					t.Run(operation+" a directory "+e.name, func(t *testing.T) {
						path := operation + " " + e.name
						d := s.addDirectory(t, path, path, projects, operation == "unrestrict")
						recorded := s.eventsAbout(t, d.ID)
						between <- func() {
							if err := e.on(t.Context(), s.records, aDirectory, d.ID); err != nil {
								t.Errorf("the directory wasn't %s: %v", e.name, err)
							}
						}
						status := c.status
						if c.recorded && operation == "unrestrict" && e.name == marking.name {
							status = http.StatusNotFound
						}
						response := s.change(t, s.owner, path, operation)
						response.Expect(t, status)
						if len(between) != 0 {
							t.Fatal("the directory never changed between the check and the commit")
						}
						if got := s.eventsAbout(t, d.ID) > recorded; got != c.recorded {
							t.Errorf("the change was recorded: %v, want %v", got, c.recorded)
						}
						if got, want := s.restricted(t, d.ID), (operation == "restrict") == c.recorded; got != want {
							t.Errorf("recorded as restricted %v, want %v", got, want)
						}
					})
				}
			}
		})
	}
}

func TestAnEditWaitsForAChangeToCommit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		over  func(*tree.Service) changes.Tree
		waits bool
	}{
		{"held", func(records *tree.Service) changes.Tree { return records }, true},
		{"compared without the lock", func(records *tree.Service) changes.Tree { return comparing{records} }, false},
	} {
		for _, e := range []edit{renaming, moving, marking} {
			t.Run(fmt.Sprintf("%s, then %s", c.name, e.name), func(t *testing.T) {
				t.Parallel()
				s := newSubject(t)
				if err := restricting.on(s, s.applier(provider)); err != nil {
					t.Fatal(err)
				}
				committing := newGate(t)
				recorder := event.NewRecorder(heldSink{s.box.Sink(), committing.hold}, "integration", event.Options{Clock: longAgo})
				unrestricted := unrestricting.start(s, changes.New(s.dependencies(c.over(s.records), recorder, s.applier(provider)), changes.Options{}))
				receive(t, "recorded unrestrict", committing.arrived)

				edited := make(chan error, 1)
				go func() { edited <- e.on(t.Context(), s.records, aDirectory, s.below.ObjectId) }()
				s.await("edit finished or waiting for the unrestrict", func(ctx context.Context) bool {
					return len(edited) > 0 || s.waiting(ctx)
				})
				if waited := len(edited) == 0; waited != c.waits {
					t.Errorf("the edit waited: %v, want %v", waited, c.waits)
				}

				committing.release()
				got := receive(t, "unrestrict", unrestricted)
				if deleted := e.name == marking.name && errors.Is(got.err, blobfs.ErrNotFound); got.err != nil && !deleted {
					t.Errorf("unrestrict: %v", got.err)
				}
				if err := receive(t, "edit", edited); err != nil {
					t.Errorf("the directory wasn't %s: %v", e.name, err)
				}
			})
		}
	}
}
