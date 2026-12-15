//go:build integration

package integration_test

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

type sharedItems struct {
	entries   []lists.Entry
	resources []*v1.ObjectReference
}

func everyItem(t *testing.T, tr listedTree) sharedItems {
	t.Helper()
	rows, err := records.DB().QueryContext(t.Context(), "SELECT name FROM blobfs_directory WHERE id = $1", blobfs.RootID)
	if err != nil {
		t.Fatalf("the root's name: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var rootName string
	if !rows.Next() {
		t.Fatalf("the root's name: no row; %v", rows.Err())
	}
	if err := rows.Scan(&rootName); err != nil {
		t.Fatalf("the root's name: %v", err)
	}
	items := sharedItems{entries: []lists.Entry{{ID: blobfs.RootID, Name: rootName, Kind: lists.KindDirectory}}}
	for _, children := range tr.children {
		for _, c := range children {
			items.entries = append(items.entries, c.entry)
		}
	}
	for _, e := range items.entries {
		items.resources = append(items.resources, &v1.ObjectReference{ObjectType: string(e.Kind), ObjectId: e.ID})
	}
	return items
}

func (items sharedItems) granted(t *testing.T, freshness *v1.ZedToken, caller string) []lists.Entry {
	t.Helper()
	answers := bulkAllowed(t, freshness, user(caller), "granted", items.resources)
	want := []lists.Entry{}
	for i, e := range items.entries {
		if answers[i] {
			want = append(want, e)
		}
	}
	slices.SortFunc(want, func(a, b lists.Entry) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.ID, b.ID))
	})
	return want
}

func lookupsFor(want []lists.Entry) int64 {
	var lookups int64
	for _, kind := range []lists.Kind{lists.KindDirectory, lists.KindFile} {
		n := 0
		for _, e := range want {
			if e.Kind == kind {
				n++
			}
		}
		lookups += int64(n/provider.Limits().MaxSearch + 1)
	}
	return lookups
}

func walkShared(t *testing.T, service *lists.Service, counted *countedReader, caller string, size int, opts lists.ListOptions, want []lists.Entry) ([]lists.Entry, int) {
	t.Helper()
	var entries []lists.Entry
	page, pages := lists.Page{Size: size}, 0
	for {
		counted.lookups.Store(0)
		got, err := service.SharedWithMe(t.Context(), caller, page, opts)
		if err != nil {
			t.Fatalf("page %d: %v", pages+1, err)
		}
		pages++
		if got.Total != len(want) {
			t.Errorf("page %d: total %d, want %d", pages, got.Total, len(want))
		}
		if n, w := counted.lookups.Load(), lookupsFor(want); n != w {
			t.Errorf("page %d: %d lookups, want %d", pages, n, w)
		}
		if len(got.Entries) > size {
			t.Fatalf("page %d: %d entries, above the size %d", pages, len(got.Entries), size)
		}
		entries = append(entries, got.Entries...)
		if got.Next == "" {
			return entries, pages
		}
		if pages > len(want) {
			t.Fatalf("%d pages for %d entries", pages, len(want))
		}
		page.After = got.Next
	}
}

func TestSharedWithMeIsExact(t *testing.T) {
	d, loaded := loadSuite(t)
	counted := &countedReader{Reader: provider}
	service, err := lists.New(records.DB(), access.New(counted))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Verify(t.Context()); err != nil {
		t.Fatalf("verify the statements: %v", err)
	}
	items := everyItem(t, listed(d, loaded))
	token := zedToken(loaded.Token)
	opts := lists.ListOptions{Freshness: atLeast(token)}

	listers := []lister{{d.RootReader.Name, d.RootReader.User}, {"a caller with no grants", newID()}}
	for _, r := range d.Readers {
		listers = append(listers, lister{r.Name, r.User})
	}
	for _, l := range listers {
		t.Run(l.name, func(t *testing.T) {
			want := items.granted(t, token, l.user)
			got, pages := walkShared(t, service, counted, l.user, listPageSize, opts, want)
			if !slices.Equal(got, want) {
				t.Errorf("entries\n%v\nwant\n%v", got, want)
			}
			if pagesWant := max(1, (len(want)+listPageSize-1)/listPageSize); pages != pagesWant {
				t.Errorf("%d pages, want %d", pages, pagesWant)
			}
			resources := make([]*v1.ObjectReference, len(got))
			for i, e := range got {
				resources[i] = &v1.ObjectReference{ObjectType: string(e.Kind), ObjectId: e.ID}
			}
			for i, open := range bulkAllowed(t, token, user(l.user), "open", resources) {
				if !open {
					t.Errorf("%s %s is listed but does not check open", got[i].Kind, got[i].ID)
				}
			}
			t.Logf("%d items granted of %d, over %d pages", len(want), len(items.entries), pages)
		})
	}

	most := d.Readers[len(d.Readers)-1]
	t.Run("a cap below the grants refuses the list", func(t *testing.T) {
		_, err := service.SharedWithMe(t.Context(), most.User, lists.Page{}, lists.ListOptions{Freshness: atLeast(token), MaxGrants: most.Grants - 1})
		if !errors.Is(err, lists.ErrTooManyGrants) {
			t.Errorf("%s with a cap of %d: %v, want ErrTooManyGrants", most.Name, most.Grants-1, err)
		}
	})

	t.Run("a cap at the grants lists them all", func(t *testing.T) {
		want := items.granted(t, token, most.User)
		if len(want) != most.Grants {
			t.Fatalf("%s holds granted on %d items, want %d", most.Name, len(want), most.Grants)
		}
		capped := lists.ListOptions{Freshness: atLeast(token), MaxGrants: most.Grants}
		got, _ := walkShared(t, service, counted, most.User, lists.MaxPageSize, capped, want)
		if !slices.Equal(got, want) {
			t.Errorf("%d entries, want %d", len(got), len(want))
		}
	})

	t.Run("a cap reached along a cursor lists or refuses whole", func(t *testing.T) {
		holder := newID()
		var grants []*v1.Relationship
		for _, r := range items.resources {
			if r.ObjectType == "file" {
				grants = append(grants, relate(r, "viewer", user(holder)))
			}
		}
		if len(grants) <= provider.Limits().MaxSearch {
			t.Fatalf("%d files; the case needs more than one batch of %d", len(grants), provider.Limits().MaxSearch)
		}
		var written *v1.ZedToken
		for batch := range slices.Chunk(grants, provider.Limits().MaxUpdates) {
			written = write(t, batch...)
		}
		want := items.granted(t, written, holder)
		atCap := lists.ListOptions{Freshness: atLeast(written), MaxGrants: len(want)}
		got, _ := walkShared(t, service, counted, holder, lists.MaxPageSize, atCap, want)
		if !slices.Equal(got, want) {
			t.Errorf("at a cap of %d: %d entries, want %d", len(want), len(got), len(want))
		}
		for _, limit := range []int{len(want) - 1, provider.Limits().MaxSearch + 1} {
			_, err := service.SharedWithMe(t.Context(), holder, lists.Page{}, lists.ListOptions{Freshness: atLeast(written), MaxGrants: limit})
			if !errors.Is(err, lists.ErrTooManyGrants) {
				t.Errorf("%d grants at a cap of %d: %v, want ErrTooManyGrants", len(want), limit, err)
			}
		}
	})

	t.Run("the authority follows its cursor in limited batches", func(t *testing.T) {
		want := map[string]bool{}
		for _, e := range items.granted(t, token, most.User) {
			if e.Kind == lists.KindFile {
				want[e.ID] = true
			}
		}
		const limit = 7
		got := map[string]bool{}
		authority, batches := access.New(provider), 0
		search := access.Search{
			Subject:      access.Subject{Type: "user", ID: most.User},
			Action:       access.Action{Name: "granted"},
			ResourceType: "file",
			Limit:        limit,
		}
		for {
			found, err := authority.Search(t.Context(), atLeast(token), search)
			if err != nil {
				t.Fatalf("batch %d: %v", batches+1, err)
			}
			batches++
			if len(found.IDs) > limit {
				t.Fatalf("batch %d: %d ids, above the limit %d", batches, len(found.IDs), limit)
			}
			for _, id := range found.IDs {
				got[id] = true
			}
			if found.Token == "" {
				break
			}
			search.Token = found.Token
		}
		if len(got) != len(want) {
			t.Errorf("%d files over %d batches, want %d", len(got), batches, len(want))
		}
		for id := range want {
			if !got[id] {
				t.Errorf("file %s is granted but no batch found it", id)
			}
		}
	})

	t.Run("a cursor continues only the list that issued it", func(t *testing.T) {
		directoryPage, err := service.DirectoryPage(t.Context(), d.RootReader.User, blobfs.RootID, lists.Page{Size: 1}, opts)
		if err != nil || directoryPage.Next == "" {
			t.Fatalf("the root's first page: next %q, %v; want a cursor", directoryPage.Next, err)
		}
		_, err = service.SharedWithMe(t.Context(), d.RootReader.User, lists.Page{After: directoryPage.Next}, opts)
		if !errors.Is(err, lists.ErrCursor) {
			t.Errorf("shared with me after a directory page's cursor: %v, want ErrCursor", err)
		}
		shared, err := service.SharedWithMe(t.Context(), most.User, lists.Page{Size: 1}, opts)
		if err != nil || shared.Next == "" {
			t.Fatalf("%s's first page: next %q, %v; want a cursor", most.Name, shared.Next, err)
		}
		_, err = service.DirectoryPage(t.Context(), d.RootReader.User, blobfs.RootID, lists.Page{After: shared.Next}, opts)
		if !errors.Is(err, lists.ErrCursor) {
			t.Errorf("the root's page after a shared list's cursor: %v, want ErrCursor", err)
		}
		_, err = service.SharedWithMe(t.Context(), d.RootReader.User, lists.Page{After: shared.Next}, opts)
		if !errors.Is(err, lists.ErrCursor) {
			t.Errorf("shared with %s after %s's cursor: %v, want ErrCursor", d.RootReader.Name, most.Name, err)
		}
	})

	t.Run("a list without a token answers with minimize_latency", func(t *testing.T) {
		reader := d.Readers[0]
		want := items.granted(t, token, reader.User)
		deadline := time.Now().Add(30 * time.Second)
		poll := time.NewTicker(100 * time.Millisecond)
		defer poll.Stop()
		for {
			got, err := service.SharedWithMe(t.Context(), reader.User, lists.Page{Size: lists.MaxPageSize}, lists.ListOptions{})
			if err != nil {
				t.Fatalf("%s: %v", reader.Name, err)
			}
			if slices.Equal(got.Entries, want) && got.Total == len(want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s without a token: %d entries, want %d", reader.Name, len(got.Entries), len(want))
			}
			<-poll.C
		}
	})
}
