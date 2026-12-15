package measure

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"

	"github.com/JaimeStill/spike-spicedb/internal/access"
	"github.com/JaimeStill/spike-spicedb/internal/dataset"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

// Term is the search term every reader's search is timed with.
const Term = "7"

var kinds = []lists.Kind{lists.KindDirectory, lists.KindFile}

type session struct {
	authority *access.Service
	lister    *lists.Service
	data      dataset.Dataset
	loaded    dataset.Loaded
	progress  io.Writer
	rootName  string
}

type reader struct {
	label string
	user  string
	root  bool
}

func (s *session) readers() []reader {
	var rs []reader
	for _, r := range s.data.Readers {
		label := plural(r.Grants, "grant", "grants")
		if len(r.Through) > 0 {
			label += fmt.Sprintf(", through %d nested groups", len(r.Through))
		}
		rs = append(rs, reader{label: label, user: r.User})
	}
	return append(rs, reader{label: "the root's viewer", user: s.data.RootReader.User, root: true})
}

type measure struct {
	name    string
	subject string
	skipped bool
	take    func(context.Context) (string, error)
}

func (s *session) measureAll(ctx context.Context) ([]Row, error) {
	var rows []Row
	for _, r := range s.readers() {
		_, _ = fmt.Fprintf(s.progress, "measure: %s\n", r.label)
		ms, err := s.measures(ctx, r)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.label, err)
		}
		timed, err := runAll(ctx, ms)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.label, err)
		}
		for i, m := range ms {
			timed[i].Reader, timed[i].Measure, timed[i].Subject = r.label, m.name, m.subject
			timed[i].Skipped = timed[i].Skipped || m.skipped
		}
		rows = append(rows, timed...)
	}
	return rows, nil
}

func runAll(ctx context.Context, ms []measure) ([]Row, error) {
	rows := make([]Row, len(ms))
	samples := make([][]time.Duration, len(ms))
	for i, m := range ms {
		if m.skipped {
			continue
		}
		result, err := m.take(ctx)
		if err != nil {
			rows[i].Result, rows[i].Skipped = "error: "+err.Error(), true
			continue
		}
		rows[i].Result = result
	}
	for run := range Runs {
		for i, m := range ms {
			if m.skipped || rows[i].Skipped {
				continue
			}
			started := time.Now()
			result, err := m.take(ctx)
			samples[i] = append(samples[i], time.Since(started))
			if err != nil {
				return nil, fmt.Errorf("%s, run %d: %w", m.name, run+1, err)
			}
			if result != rows[i].Result {
				return nil, fmt.Errorf("%s, run %d: %s, but the warm-up gave %s", m.name, run+1, result, rows[i].Result)
			}
		}
	}
	for i := range ms {
		rows[i].Timing = Summarize(samples[i])
	}
	return rows, nil
}

func (s *session) measures(ctx context.Context, r reader) ([]measure, error) {
	page, err := s.directoryPage(ctx, r)
	if err != nil {
		return nil, err
	}
	return []measure{
		s.lookupMeasure(r, "granted"),
		s.lookupMeasure(r, "view"),
		page,
		{name: "shared with me", take: func(ctx context.Context) (string, error) {
			return listed(s.lister.SharedWithMe(ctx, r.user, lists.Page{}, lists.ListOptions{}))
		}},
		{name: "search", subject: strconv.Quote(Term), take: func(ctx context.Context) (string, error) {
			return listed(s.lister.Search(ctx, r.user, Term, lists.Page{}, lists.ListOptions{}))
		}},
	}, nil
}

func (s *session) lookupMeasure(r reader, permission string) measure {
	return measure{
		name:    "LookupResources " + permission,
		subject: "directory and file",
		take: func(ctx context.Context) (string, error) {
			found, err := s.lookUp(ctx, nil, r.user, permission)
			if err != nil {
				return "", err
			}
			directories, files := len(found[lists.KindDirectory]), len(found[lists.KindFile])
			return fmt.Sprintf("%s: %s, %s", count(directories+files), plural(directories, "directory", "directories"), plural(files, "file", "files")), nil
		},
	}
}

func listed(l lists.Listing, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("first page %s, total %s", count(len(l.Entries)), count(l.Total)), nil
}

func (s *session) directoryPage(ctx context.Context, r reader) (measure, error) {
	m := measure{name: "directory page"}
	children := s.children()
	chosen := "/"
	if !r.root {
		found, err := s.lookUp(ctx, nil, r.user, "view")
		if err != nil {
			return measure{}, fmt.Errorf("choose a directory: %w", err)
		}
		paths := s.paths()
		var opened []string
		for _, id := range found[lists.KindDirectory] {
			opened = append(opened, paths[id])
		}
		if len(opened) == 0 {
			m.skipped = true
			return m, nil
		}
		chosen = slices.MaxFunc(opened, func(a, b string) int {
			return cmp.Or(cmp.Compare(children[a], children[b]), cmp.Compare(b, a))
		})
	}
	id := s.loaded.Directories[chosen]
	m.subject = fmt.Sprintf("%s (%s)", chosen, plural(children[chosen], "child", "children"))
	m.take = func(ctx context.Context) (string, error) {
		return listed(s.lister.DirectoryPage(ctx, r.user, id, lists.Page{}, lists.ListOptions{}))
	}
	return m, nil
}

func (s *session) children() map[string]int {
	children := map[string]int{}
	for _, dir := range s.data.Directories {
		children[path.Dir(dir.Path)]++
	}
	for _, f := range s.data.Files {
		children[path.Dir(f.Path)]++
	}
	return children
}

func (s *session) paths() map[string]string {
	paths := make(map[string]string, len(s.loaded.Directories))
	for p, id := range s.loaded.Directories {
		paths[id] = p
	}
	return paths
}

func (s *session) lookUp(ctx context.Context, freshness *v1.ZedToken, caller, permission string) (map[lists.Kind][]string, error) {
	found := map[lists.Kind][]string{}
	for _, kind := range kinds {
		found[kind] = []string{}
		seen := map[string]bool{}
		var after *v1.Cursor
		for {
			batch, err := s.authority.Lookup(ctx, freshness, access.User(caller), permission, string(kind), access.LookupPage{After: after})
			if err != nil {
				return nil, fmt.Errorf("%s on %s: %w", permission, kind, err)
			}
			for _, id := range batch.IDs {
				if !seen[id] {
					seen[id] = true
					found[kind] = append(found[kind], id)
				}
			}
			if batch.Next == nil {
				break
			}
			after = batch.Next
		}
	}
	return found, nil
}
