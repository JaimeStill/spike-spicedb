package dataset

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

// LoadOptions configures Dataset.Load. The zero value selects every default.
type LoadOptions struct {
	// Workers is how many directories or files Load writes at once. The
	// default is 8.
	Workers int
}

// Importer is the access engine's bulk import, which go-access's Writer
// leaves out: it writes any number of relationships, each named once, and
// repeating it converges. A composition root adapts its provider's native
// import to it.
type Importer interface {
	Import(ctx context.Context, relationships []access.Relationship) (Imported, error)
}

// Imported is the outcome of an Importer's import: a token at least as fresh
// as every relationship it wrote, which access.AtLeast takes, and whether
// they were touched, because the engine already held one of them, rather
// than imported.
type Imported struct {
	Token   string
	Touched bool
}

// Loaded is what a Load wrote: the id of every directory by path, the root
// included, and how the access engine took the relationships.
type Loaded struct {
	Directories map[string]string
	Imported
}

// Load writes the Dataset: the directories, level by level, then the
// restrictions and the files to records, then every relationship to
// relationships in one import. A restricted directory gets parent alone, every
// other directory and every file its parent's links.
func (d Dataset) Load(ctx context.Context, records *tree.Service, relationships Importer, opts LoadOptions) (Loaded, error) {
	if records == nil {
		panic("dataset: Dataset.Load requires a tree.Service")
	}
	if relationships == nil {
		panic("dataset: Dataset.Load requires an Importer")
	}
	workers := opts.Workers
	if workers < 1 {
		workers = 8
	}
	ids, err := d.loadDirectories(ctx, records, workers)
	if err != nil {
		return Loaded{}, err
	}
	err = each(ctx, workers, len(d.Directories), func(ctx context.Context, i int) error {
		if !d.Directories[i].Restricted {
			return nil
		}
		return records.Restrict(ctx, records.DB(), ids[d.Directories[i].Path])
	})
	if err != nil {
		return Loaded{}, fmt.Errorf("dataset: record the restrictions: %w", err)
	}
	err = each(ctx, workers, len(d.Files), func(ctx context.Context, i int) error {
		f := d.Files[i]
		if _, err := records.EnsureFile(ctx, f.ID, ids[path.Dir(f.Path)], path.Base(f.Path)); err != nil {
			return fmt.Errorf("file %s: %w", f.Path, err)
		}
		return nil
	})
	if err != nil {
		return Loaded{}, fmt.Errorf("dataset: %w", err)
	}
	imported, err := relationships.Import(ctx, d.relationships(ids))
	if err != nil {
		return Loaded{}, fmt.Errorf("dataset: %w", err)
	}
	return Loaded{Directories: ids, Imported: imported}, nil
}

func (d Dataset) loadDirectories(ctx context.Context, records *tree.Service, workers int) (map[string]string, error) {
	ids := map[string]string{"/": blobfs.RootID}
	var levels [][]Directory
	for _, dir := range d.Directories {
		level := strings.Count(dir.Path, "/")
		for len(levels) < level {
			levels = append(levels, nil)
		}
		levels[level-1] = append(levels[level-1], dir)
	}
	var mu sync.Mutex
	for _, level := range levels {
		err := each(ctx, workers, len(level), func(ctx context.Context, i int) error {
			p := level[i].Path
			mu.Lock()
			parent := ids[path.Dir(p)]
			mu.Unlock()
			row, err := records.EnsureDirectory(ctx, parent, path.Base(p))
			if err != nil {
				return fmt.Errorf("directory %s: %w", p, err)
			}
			mu.Lock()
			ids[p] = row.ID
			mu.Unlock()
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("dataset: %w", err)
		}
	}
	return ids, nil
}

func (d Dataset) relationships(ids map[string]string) []access.Relationship {
	items := make(map[string]access.Resource, len(ids)+len(d.Files))
	for p, id := range ids {
		items[p] = access.Resource{Type: "directory", ID: id}
	}
	var rs []access.Relationship
	relate := func(resource access.Resource, relation string, subject access.Subject) {
		rs = append(rs, access.Relationship{Resource: resource, Relation: relation, Subject: subject})
	}
	for _, dir := range d.Directories {
		directory, parent := items[dir.Path], itself(items[path.Dir(dir.Path)])
		relate(directory, "parent", parent)
		if !dir.Restricted {
			relate(directory, "access_parent", parent)
		}
	}
	for _, f := range d.Files {
		file := access.Resource{Type: "file", ID: f.ID}
		items[f.Path] = file
		relate(file, "parent", itself(items[path.Dir(f.Path)]))
	}
	for _, g := range d.Groups {
		group := access.Resource{Type: "group", ID: g.ID}
		for _, u := range g.Users {
			relate(group, "member", Subject{User: u}.reference())
		}
		for _, inner := range g.Groups {
			relate(group, "member", Subject{Group: inner}.reference())
		}
	}
	for _, grant := range d.Grants {
		relate(items[grant.Path], grant.Relation, grant.Subject.reference())
	}
	return rs
}

func itself(r access.Resource) access.Subject {
	return access.Subject{Type: r.Type, ID: r.ID}
}

func (s Subject) reference() access.Subject {
	if s.Group != "" {
		return access.Subject{Type: "group", ID: s.Group, Relation: "member"}
	}
	return access.Subject{Type: "user", ID: s.User}
}

func each(ctx context.Context, workers, n int, do func(context.Context, int) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(workers, n) {
		wg.Go(func() {
			for i := range next {
				if err := do(ctx, i); err != nil {
					cancel(err)
				}
			}
		})
	}
feed:
	for i := range n {
		select {
		case next <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	return context.Cause(ctx)
}
