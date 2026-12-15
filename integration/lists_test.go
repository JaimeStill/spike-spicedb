//go:build integration

package integration_test

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	"github.com/JaimeStill/spike-spicedb/internal/access"
	"github.com/JaimeStill/spike-spicedb/internal/dataset"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const listPageSize = 3

type countedAuthority struct {
	*access.Service
	checks, bulks, lookups atomic.Int64
}

func (a *countedAuthority) Allowed(ctx context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) (bool, error) {
	a.checks.Add(1)
	return a.Service.Allowed(ctx, freshness, subject, permission, resource)
}

func (a *countedAuthority) AllowedAmong(ctx context.Context, freshness *v1.ZedToken, items []*v1.CheckBulkPermissionsRequestItem) ([]bool, error) {
	a.bulks.Add(1)
	return a.Service.AllowedAmong(ctx, freshness, items)
}

func (a *countedAuthority) Lookup(ctx context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission, resourceType string, page access.LookupPage) (access.Found, error) {
	a.lookups.Add(1)
	return a.Service.Lookup(ctx, freshness, subject, permission, resourceType, page)
}

type child struct {
	entry      lists.Entry
	restricted bool
}

type listedTree struct {
	directories []string
	children    map[string][]child
}

func listed(d dataset.Dataset, loaded dataset.Loaded) listedTree {
	tr := listedTree{directories: []string{blobfs.RootID}, children: map[string][]child{}}
	for _, dir := range d.Directories {
		id, parent := loaded.Directories[dir.Path], loaded.Directories[path.Dir(dir.Path)]
		tr.directories = append(tr.directories, id)
		tr.children[parent] = append(tr.children[parent], child{
			entry:      lists.Entry{ID: id, Name: path.Base(dir.Path), Kind: lists.KindDirectory},
			restricted: dir.Restricted,
		})
	}
	for _, f := range d.Files {
		parent := loaded.Directories[path.Dir(f.Path)]
		tr.children[parent] = append(tr.children[parent], child{
			entry: lists.Entry{ID: f.ID, Name: path.Base(f.Path), Kind: lists.KindFile},
		})
	}
	return tr
}

func bulkAllowed(t *testing.T, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resources []*v1.ObjectReference) []bool {
	t.Helper()
	answers := make([]bool, 0, len(resources))
	for batch := range slices.Chunk(resources, 500) {
		items := make([]*v1.CheckBulkPermissionsRequestItem, len(batch))
		for i, r := range batch {
			items[i] = &v1.CheckBulkPermissionsRequestItem{Resource: r, Permission: permission, Subject: subject}
		}
		response, err := client.CheckBulkPermissions(t.Context(), &v1.CheckBulkPermissionsRequest{
			Consistency: &v1.Consistency{Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: freshness}},
			Items:       items,
		})
		if err != nil {
			t.Fatalf("bulk check of %s on %d items: %v", permission, len(items), err)
		}
		for i, pair := range response.Pairs {
			r := pair.Request.Resource
			if r.ObjectType != batch[i].ObjectType || r.ObjectId != batch[i].ObjectId {
				t.Fatalf("bulk answer %d is for %s:%s, want %s:%s", i, r.ObjectType, r.ObjectId, batch[i].ObjectType, batch[i].ObjectId)
			}
			if failure := pair.GetError(); failure != nil {
				t.Fatalf("bulk check of %s on %s:%s: %s", permission, r.ObjectType, r.ObjectId, failure.Message)
			}
			answers = append(answers, pair.GetItem().GetPermissionship() == v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION)
		}
	}
	return answers
}

func (tr listedTree) expected(t *testing.T, freshness *v1.ZedToken, subject *v1.SubjectReference, directoryID string) []lists.Entry {
	t.Helper()
	children := tr.children[directoryID]
	resources := make([]*v1.ObjectReference, len(children))
	for i, c := range children {
		resources[i] = &v1.ObjectReference{ObjectType: string(c.entry.Kind), ObjectId: c.entry.ID}
	}
	opens := bulkAllowed(t, freshness, subject, "open", resources)
	manages := bulkAllowed(t, freshness, subject, "manage", resources)
	want := []lists.Entry{}
	for i, c := range children {
		switch {
		case opens[i]:
			want = append(want, c.entry)
		case c.restricted && manages[i]:
			e := c.entry
			e.NameOnly = true
			want = append(want, e)
		}
	}
	slices.SortFunc(want, func(a, b lists.Entry) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.ID, b.ID))
	})
	return want
}

func (tr listedTree) restrictedChildren(directoryID string) int {
	n := 0
	for _, c := range tr.children[directoryID] {
		if c.restricted {
			n++
		}
	}
	return n
}

type walked struct {
	entries []lists.Entry
	pages   int
	next    lists.Cursor
}

func walk(t *testing.T, lister *lists.Service, counted *countedAuthority, tr listedTree, caller, directoryID string, opts lists.ListOptions, want int) walked {
	t.Helper()
	var w walked
	page := lists.Page{Size: listPageSize}
	bulks := int64(min(1, tr.restrictedChildren(directoryID)))
	for {
		counted.checks.Store(0)
		counted.bulks.Store(0)
		got, err := lister.DirectoryPage(t.Context(), caller, directoryID, page, opts)
		if err != nil {
			t.Fatalf("directory %s, page %d: %v", directoryID, w.pages+1, err)
		}
		w.pages++
		if got.Total != want {
			t.Errorf("directory %s, page %d: total %d, want %d", directoryID, w.pages, got.Total, want)
		}
		if c, b := counted.checks.Load(), counted.bulks.Load(); c != 1 || b != bulks {
			t.Errorf("directory %s, page %d: %d checks and %d bulk checks, want 1 and %d", directoryID, w.pages, c, b, bulks)
		}
		if len(got.Entries) > listPageSize {
			t.Fatalf("directory %s, page %d: %d entries, above the size %d", directoryID, w.pages, len(got.Entries), listPageSize)
		}
		w.entries = append(w.entries, got.Entries...)
		if w.next == "" {
			w.next = got.Next
		}
		if got.Next == "" {
			return w
		}
		if w.pages > want {
			t.Fatalf("directory %s: %d pages for %d entries", directoryID, w.pages, want)
		}
		page.After = got.Next
	}
}

type lister struct {
	name string
	user string
}

func restrictedBelowTheRoot(t *testing.T, d dataset.Dataset) string {
	t.Helper()
	for _, dir := range d.Directories {
		if dir.Restricted && path.Dir(dir.Path) != "/" {
			return dir.Path
		}
	}
	t.Fatal("no restricted directory sits below a directory other than the root; the suite's data needs one")
	return ""
}

func TestDirectoryPagesAreExact(t *testing.T) {
	d, loaded := loadSuite(t)
	counted := &countedAuthority{Service: authority}
	service, err := lists.New(records.DB(), counted)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Verify(t.Context()); err != nil {
		t.Fatalf("verify the statements: %v", err)
	}
	tr := listed(d, loaded)

	above := path.Dir(restrictedBelowTheRoot(t, d))
	rootOwner := lister{"the root's owner", newID()}
	owner := lister{"the owner of " + above + ", above a restricted directory", newID()}
	token := write(t,
		relate(directory(blobfs.RootID), "owner", user(rootOwner.user)),
		relate(directory(loaded.Directories[above]), "owner", user(owner.user)))
	opts := lists.ListOptions{Freshness: token}

	listers := []lister{{d.RootReader.Name, d.RootReader.User}, rootOwner, owner}
	for _, r := range d.Readers {
		listers = append(listers, lister{r.Name, r.User})
	}

	directories := make([]*v1.ObjectReference, len(tr.directories))
	for i, id := range tr.directories {
		directories[i] = directory(id)
	}
	var crossed lists.Cursor
	var allRefused, allNameOnly int
	for _, l := range listers {
		t.Run(l.name, func(t *testing.T) {
			opens := bulkAllowed(t, token, user(l.user), "open", directories)
			var opened, refusedPages, pages, entries, nameOnly int
			for i, id := range tr.directories {
				if !opens[i] {
					refusedPages++
					_, err := service.DirectoryPage(t.Context(), l.user, id, lists.Page{Size: listPageSize}, opts)
					if !errors.Is(err, lists.ErrNotFound) {
						t.Errorf("directory %s, which it may not open: %v, want ErrNotFound", id, err)
					}
					continue
				}
				opened++
				want := tr.expected(t, token, user(l.user), id)
				w := walk(t, service, counted, tr, l.user, id, opts, len(want))
				if !slices.Equal(w.entries, want) {
					t.Errorf("directory %s: entries\n%v\nwant\n%v", id, w.entries, want)
				}
				if pagesWant := max(1, (len(want)+listPageSize-1)/listPageSize); w.pages != pagesWant {
					t.Errorf("directory %s: %d pages, want %d", id, w.pages, pagesWant)
				}
				if crossed == "" && w.next != "" && id != blobfs.RootID {
					crossed = w.next
				}
				pages += w.pages
				entries += len(w.entries)
				for _, e := range w.entries {
					if e.NameOnly {
						nameOnly++
					}
				}
			}
			t.Logf("%d directories opened, %d refused; %d pages, %d entries, %d by name only", opened, refusedPages, pages, entries, nameOnly)
			allRefused += refusedPages
			allNameOnly += nameOnly
		})
	}

	if allRefused == 0 || allNameOnly == 0 {
		t.Errorf("%d refusals and %d entries by name only; the suite's data needs both", allRefused, allNameOnly)
	}

	t.Run("a cursor continues only the directory that issued it", func(t *testing.T) {
		if crossed == "" {
			t.Fatal("no directory past the root ran to a second page")
		}
		_, err := service.DirectoryPage(t.Context(), rootOwner.user, blobfs.RootID, lists.Page{Size: listPageSize, After: crossed}, opts)
		if !errors.Is(err, lists.ErrCursor) {
			t.Errorf("the root's page after another directory's cursor: %v, want ErrCursor", err)
		}
	})

	t.Run("a page without a token answers with minimize_latency", func(t *testing.T) {
		want := tr.expected(t, token, user(d.RootReader.User), blobfs.RootID)
		deadline := time.Now().Add(30 * time.Second)
		poll := time.NewTicker(100 * time.Millisecond)
		defer poll.Stop()
		for {
			got, err := service.DirectoryPage(t.Context(), d.RootReader.User, blobfs.RootID, lists.Page{Size: lists.MaxPageSize}, lists.ListOptions{})
			if err == nil && slices.Equal(got.Entries, want) && got.Total == len(want) {
				return
			}
			if err != nil && !errors.Is(err, lists.ErrNotFound) {
				t.Fatalf("the root's page: %v", err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("the root's page without a token: %v; %d entries, want %d", err, len(got.Entries), len(want))
			}
			<-poll.C
		}
	})
}
