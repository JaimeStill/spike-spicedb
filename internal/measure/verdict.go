package measure

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	"github.com/JaimeStill/spike-spicedb/internal/access"
	"github.com/JaimeStill/spike-spicedb/internal/dataset"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const (
	bulkBatch   = 500
	bulkWorkers = 8
)

type verdict struct {
	most      string
	grants    int
	found     int
	lookupErr error
	checks    []listCheck
}

type listCheck struct {
	reader string
	list   string
	wanted string
	Compared
	walk        bool
	directories int
	refused     int
}

func (c listCheck) holds() bool {
	return c.Mismatch == ""
}

func (v verdict) whole() bool {
	return v.lookupErr == nil && v.found == v.grants
}

func (v verdict) holds() bool {
	for _, c := range v.checks {
		if !c.holds() {
			return false
		}
	}
	return v.whole()
}

func (s *session) verdict(ctx context.Context) (verdict, error) {
	_, _ = fmt.Fprintln(s.progress, "measure: the verdict's checks")
	most := slices.MaxFunc(s.data.Readers, func(a, b dataset.Reader) int { return cmp.Compare(a.Grants, b.Grants) })
	v := verdict{most: plural(most.Grants, "grant", "grants"), grants: most.Grants}
	found, err := s.lookUp(ctx, s.loaded.Token, most.User, "granted")
	if err != nil {
		v.lookupErr = err
	}
	for _, ids := range found {
		v.found += len(ids)
	}

	t := s.itemTree()
	readers := s.readers()
	checks := make([][]listCheck, len(readers))
	errs := make([]error, len(readers))
	var wg sync.WaitGroup
	for i, r := range readers {
		wg.Go(func() {
			checks[i], errs[i] = s.exactness(ctx, r, t)
			if errs[i] != nil {
				errs[i] = fmt.Errorf("%s: %w", r.label, errs[i])
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return verdict{}, err
	}
	for _, c := range checks {
		v.checks = append(v.checks, c...)
	}
	return v, nil
}

type item struct {
	entry      lists.Entry
	path       string
	restricted bool
}

type itemTree struct {
	items    []item
	refs     []*v1.ObjectReference
	children map[string][]int
}

func (s *session) itemTree() itemTree {
	t := itemTree{
		items:    []item{{entry: lists.Entry{ID: blobfs.RootID, Name: s.rootName, Kind: lists.KindDirectory}, path: "/"}},
		children: map[string][]int{},
	}
	add := func(it item) {
		parent := s.loaded.Directories[path.Dir(it.path)]
		t.children[parent] = append(t.children[parent], len(t.items))
		t.items = append(t.items, it)
	}
	for _, dir := range s.data.Directories {
		id := s.loaded.Directories[dir.Path]
		add(item{entry: lists.Entry{ID: id, Name: path.Base(dir.Path), Kind: lists.KindDirectory}, path: dir.Path, restricted: dir.Restricted})
	}
	for _, f := range s.data.Files {
		add(item{entry: lists.Entry{ID: f.ID, Name: path.Base(f.Path), Kind: lists.KindFile}, path: f.Path})
	}
	for _, it := range t.items {
		t.refs = append(t.refs, access.Object(string(it.entry.Kind), it.entry.ID))
	}
	return t
}

type answers struct {
	granted, open, manage []bool
}

func (s *session) answers(ctx context.Context, caller string, t itemTree) (answers, error) {
	var a answers
	var err error
	if a.granted, err = s.bulk(ctx, caller, "granted", t.refs); err != nil {
		return answers{}, err
	}
	if a.open, err = s.bulk(ctx, caller, "open", t.refs); err != nil {
		return answers{}, err
	}
	var restricted []int
	var refs []*v1.ObjectReference
	for i, it := range t.items {
		if it.restricted {
			restricted = append(restricted, i)
			refs = append(refs, t.refs[i])
		}
	}
	managed, err := s.bulk(ctx, caller, "manage", refs)
	if err != nil {
		return answers{}, err
	}
	a.manage = make([]bool, len(t.items))
	for j, i := range restricted {
		a.manage[i] = managed[j]
	}
	return a, nil
}

func (a answers) visible(t itemTree, i int) (lists.Entry, bool) {
	e := t.items[i].entry
	switch {
	case a.open[i]:
		return e, true
	case t.items[i].restricted && a.manage[i]:
		e.NameOnly = true
		return e, true
	}
	return lists.Entry{}, false
}

func ordered(entries []lists.Entry) []lists.Entry {
	slices.SortFunc(entries, func(a, b lists.Entry) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.ID, b.ID))
	})
	return entries
}

type exactness struct {
	*session
	reader
	tree    itemTree
	answers answers
	opts    lists.ListOptions
}

func (s *session) exactness(ctx context.Context, r reader, t itemTree) ([]listCheck, error) {
	a, err := s.answers(ctx, r.user, t)
	if err != nil {
		return nil, err
	}
	x := exactness{session: s, reader: r, tree: t, answers: a, opts: lists.ListOptions{Freshness: s.loaded.Token}}
	checks := []listCheck{x.shared(ctx), x.searched(ctx), x.directoryPages(ctx)}
	_, _ = fmt.Fprintf(s.progress, "measure: the verdict's checks for %s done\n", r.label)
	return checks, nil
}

func (x exactness) shared(ctx context.Context) listCheck {
	want := []lists.Entry{}
	for i, it := range x.tree.items {
		if x.answers.granted[i] {
			want = append(want, it.entry)
		}
	}
	return listCheck{
		reader: x.label, list: "shared with me",
		wanted: fmt.Sprintf("the %s granted", checking(len(want), "item", "items")),
		Compared: Compare(ctx, ordered(want), func(ctx context.Context, p lists.Page) (lists.Listing, error) {
			return x.lister.SharedWithMe(ctx, x.user, p, x.opts)
		}),
	}
}

func (x exactness) searched(ctx context.Context) listCheck {
	want := []lists.Entry{}
	nameOnly := 0
	for i := range x.tree.items {
		if e, ok := x.answers.visible(x.tree, i); ok {
			want = append(want, e)
			if e.NameOnly {
				nameOnly++
			}
		}
	}
	return listCheck{
		reader: x.label, list: `search ""`,
		wanted: fmt.Sprintf("the %s open and the %s manage without open",
			checking(len(want)-nameOnly, "item", "items"), checking(nameOnly, "restricted directory", "restricted directories")),
		Compared: Compare(ctx, ordered(want), func(ctx context.Context, p lists.Page) (lists.Listing, error) {
			return x.lister.Search(ctx, x.user, "", p, x.opts)
		}),
	}
}

func (x exactness) directoryPages(ctx context.Context) listCheck {
	c := listCheck{reader: x.label, list: "directory pages", wanted: "each directory's children that check open, or manage without open", walk: true}
	var directories []int
	for i, it := range x.tree.items {
		if it.entry.Kind == lists.KindDirectory {
			directories = append(directories, i)
		}
	}
	results := make([]Compared, len(directories))
	next := make(chan int)
	var wg sync.WaitGroup
	for range bulkWorkers {
		wg.Go(func() {
			for n := range next {
				results[n] = x.directoryWalk(ctx, directories[n])
			}
		})
	}
	for n := range directories {
		next <- n
	}
	close(next)
	wg.Wait()
	for n, d := range directories {
		if x.answers.open[d] {
			c.directories++
		} else {
			c.refused++
		}
		c.Pages += results[n].Pages
		c.Entries += results[n].Entries
		if c.Mismatch == "" && results[n].Mismatch != "" {
			c.Mismatch = fmt.Sprintf("directory %s: %s", x.tree.items[d].path, results[n].Mismatch)
		}
	}
	return c
}

func (x exactness) directoryWalk(ctx context.Context, d int) Compared {
	id := x.tree.items[d].entry.ID
	if !x.answers.open[d] {
		_, err := x.lister.DirectoryPage(ctx, x.user, id, lists.Page{Size: lists.MaxPageSize}, x.opts)
		switch {
		case errors.Is(err, lists.ErrNotFound):
			return Compared{}
		case err == nil:
			return Compared{Mismatch: "listed, but open checks no; want lists.ErrNotFound"}
		}
		return Compared{Mismatch: fmt.Sprintf("%v; want lists.ErrNotFound, as open checks no", err)}
	}
	want := []lists.Entry{}
	for _, i := range x.tree.children[id] {
		if e, ok := x.answers.visible(x.tree, i); ok {
			want = append(want, e)
		}
	}
	return Compare(ctx, ordered(want), func(ctx context.Context, p lists.Page) (lists.Listing, error) {
		return x.lister.DirectoryPage(ctx, x.user, id, p, x.opts)
	})
}

func checking(n int, one, many string) string {
	if n == 1 {
		return plural(n, one, many) + " that checks"
	}
	return plural(n, one, many) + " that check"
}

func (s *session) bulk(ctx context.Context, caller, permission string, refs []*v1.ObjectReference) ([]bool, error) {
	answers := make([]bool, len(refs))
	var chunks [][2]int
	for start := 0; start < len(refs); start += bulkBatch {
		chunks = append(chunks, [2]int{start, min(start+bulkBatch, len(refs))})
	}
	errs := make([]error, len(chunks))
	next := make(chan int)
	var wg sync.WaitGroup
	for range bulkWorkers {
		wg.Go(func() {
			for c := range next {
				start, end := chunks[c][0], chunks[c][1]
				items := make([]*v1.CheckBulkPermissionsRequestItem, 0, end-start)
				for _, r := range refs[start:end] {
					items = append(items, &v1.CheckBulkPermissionsRequestItem{Resource: r, Permission: permission, Subject: access.User(caller)})
				}
				allowed, err := s.authority.AllowedAmong(ctx, s.loaded.Token, items)
				if err != nil {
					errs[c] = fmt.Errorf("%s on %d items: %w", permission, len(items), err)
					continue
				}
				copy(answers[start:end], allowed)
			}
		})
	}
	for c := range chunks {
		next <- c
	}
	close(next)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return answers, nil
}

func (v verdict) write(w io.Writer) error {
	lines := []string{"", "Verdict: the lists hold at this size; nothing here stops the spike for OpenFGA to be reconsidered"}
	if !v.holds() {
		lines[1] = "Verdict: the spike stops for OpenFGA to be reconsidered"
	}
	switch {
	case v.lookupErr != nil:
		lines = append(lines, fmt.Sprintf("  (a) FAIL: the granted lookup of the reader with %s failed: %v", v.most, v.lookupErr))
	case v.found != v.grants:
		lines = append(lines, fmt.Sprintf("  (a) FAIL: the granted lookup of the reader with %s returned %s of them", v.most, count(v.found)))
	default:
		lines = append(lines, fmt.Sprintf("  (a) pass: the granted lookup of the reader with %s returned all %s, without error", v.most, count(v.found)))
	}
	for _, c := range v.checks {
		result := "pass"
		if !c.holds() {
			result = "FAIL"
		}
		line := fmt.Sprintf("  (b) %s: %s: %s: %s, %s compared with %s",
			result, c.reader, c.list, plural(c.Pages, "page", "pages"), plural(c.Entries, "entry", "entries"), c.wanted)
		if c.walk {
			line = fmt.Sprintf("  (b) %s: %s: %s: %s walked in %s, %s compared with %s; %s refused with ErrNotFound, as open checks no",
				result, c.reader, c.list, plural(c.directories, "directory", "directories"), plural(c.Pages, "page", "pages"),
				plural(c.Entries, "entry", "entries"), c.wanted, plural(c.refused, "directory", "directories"))
		}
		if !c.holds() {
			line += ": " + c.Mismatch
		}
		lines = append(lines, line)
	}
	_, err := io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}
