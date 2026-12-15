package dataset

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	"github.com/JaimeStill/spike-spicedb/internal/access"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

// LoadOptions configures Dataset.Load. The zero value selects every default.
type LoadOptions struct {
	// Workers is how many directories or files Load writes at once. The
	// default is 8.
	Workers int
}

// Loaded is what a Load wrote: the id of every directory by path, the root
// included, and how SpiceDB took the relationships.
type Loaded struct {
	Directories map[string]string
	access.Imported
}

// Load writes the Dataset: the directories, level by level, then the
// restrictions and the files to records, then every relationship to
// authority in one import. A restricted directory gets parent alone, every
// other directory and every file its parent's links.
func (d Dataset) Load(ctx context.Context, records *tree.Service, authority *access.Service, opts LoadOptions) (Loaded, error) {
	if records == nil {
		panic("dataset: Dataset.Load requires a tree.Service")
	}
	if authority == nil {
		panic("dataset: Dataset.Load requires an access.Service")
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
		return records.Restrict(ctx, ids[d.Directories[i].Path])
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
	imported, err := authority.Import(ctx, d.relationships(ids))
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

func (d Dataset) relationships(ids map[string]string) []*v1.Relationship {
	objects := make(map[string]*v1.ObjectReference, len(ids)+len(d.Files))
	for p, id := range ids {
		objects[p] = access.Object("directory", id)
	}
	var rs []*v1.Relationship
	for _, dir := range d.Directories {
		directory, parent := objects[dir.Path], access.Itself(objects[path.Dir(dir.Path)])
		rs = append(rs, access.Relate(directory, "parent", parent))
		if !dir.Restricted {
			rs = append(rs, access.Relate(directory, "access_parent", parent))
		}
	}
	for _, f := range d.Files {
		file := access.Object("file", f.ID)
		objects[f.Path] = file
		rs = append(rs, access.Relate(file, "parent", access.Itself(objects[path.Dir(f.Path)])))
	}
	for _, g := range d.Groups {
		group := access.Object("group", g.ID)
		for _, u := range g.Users {
			rs = append(rs, access.Relate(group, "member", access.User(u)))
		}
		for _, inner := range g.Groups {
			rs = append(rs, access.Relate(group, "member", access.Members(inner)))
		}
	}
	for _, grant := range d.Grants {
		rs = append(rs, access.Relate(objects[grant.Path], grant.Relation, grant.Subject.reference()))
	}
	return rs
}

func (s Subject) reference() *v1.SubjectReference {
	if s.Group != "" {
		return access.Members(s.Group)
	}
	return access.User(s.User)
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
