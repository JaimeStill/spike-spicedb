//go:build integration

package integration_test

import (
	"cmp"
	"errors"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

type searchedItems struct {
	sharedItems
	restricted []bool
}

func searchable(t *testing.T, tr listedTree) searchedItems {
	t.Helper()
	items := searchedItems{sharedItems: everyItem(t, tr)}
	restricted := map[string]bool{}
	for _, children := range tr.children {
		for _, c := range children {
			restricted[c.entry.ID] = c.restricted
		}
	}
	for _, e := range items.entries {
		items.restricted = append(items.restricted, restricted[e.ID])
	}
	return items
}

type searchAnswers struct {
	opens, manages []bool
	lookups        int64
}

func (items searchedItems) answers(t *testing.T, freshness *v1.ZedToken, caller string) searchAnswers {
	t.Helper()
	a := searchAnswers{
		opens:   bulkAllowed(t, freshness, user(caller), "open", items.resources),
		manages: bulkAllowed(t, freshness, user(caller), "manage", items.resources),
	}
	granted := items.granted(t, freshness, caller)
	var directories []*v1.ObjectReference
	for _, r := range items.resources {
		if r.ObjectType == "directory" {
			directories = append(directories, r)
		}
	}
	owned := 0
	for _, yes := range bulkAllowed(t, freshness, user(caller), "owned", directories) {
		if yes {
			owned++
		}
	}
	a.lookups = lookupsFor(granted) + int64(owned/provider.Limits().MaxSearch+1)
	return a
}

func (items searchedItems) matching(a searchAnswers, term string) []lists.Entry {
	want := []lists.Entry{}
	for i, e := range items.entries {
		if !strings.Contains(strings.ToLower(e.Name), strings.ToLower(term)) {
			continue
		}
		switch {
		case a.opens[i]:
			want = append(want, e)
		case items.restricted[i] && a.manages[i]:
			e.NameOnly = true
			want = append(want, e)
		}
	}
	slices.SortFunc(want, func(a, b lists.Entry) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.ID, b.ID))
	})
	return want
}

func walkSearch(t *testing.T, service *lists.Service, counted *countedReader, caller, term string, opts lists.ListOptions, want []lists.Entry, lookups int64) ([]lists.Entry, int) {
	t.Helper()
	var entries []lists.Entry
	page, pages := lists.Page{Size: listPageSize}, 0
	for {
		counted.checks.Store(0)
		counted.bulks.Store(0)
		counted.lookups.Store(0)
		got, err := service.Search(t.Context(), caller, term, page, opts)
		if err != nil {
			t.Fatalf("%q, page %d: %v", term, pages+1, err)
		}
		pages++
		if got.Total != len(want) {
			t.Errorf("%q, page %d: total %d, want %d", term, pages, got.Total, len(want))
		}
		if c, b, l := counted.checks.Load(), counted.bulks.Load(), counted.lookups.Load(); c != 0 || b != 0 || l != lookups {
			t.Errorf("%q, page %d: %d checks, %d bulk checks, and %d lookups, want 0, 0, and %d", term, pages, c, b, l, lookups)
		}
		if len(got.Entries) > listPageSize {
			t.Fatalf("%q, page %d: %d entries, above the size %d", term, pages, len(got.Entries), listPageSize)
		}
		entries = append(entries, got.Entries...)
		if got.Next == "" {
			return entries, pages
		}
		if pages > len(want) {
			t.Fatalf("%q: %d pages for %d entries", term, pages, len(want))
		}
		page.After = got.Next
	}
}

func TestSearchIsExact(t *testing.T) {
	d, loaded := loadSuite(t)
	counted := &countedReader{Reader: provider}
	service, err := lists.New(records.DB(), access.New(counted))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Verify(t.Context()); err != nil {
		t.Fatalf("verify the statements: %v", err)
	}
	tr := listed(d, loaded)
	items := searchable(t, tr)

	restricted := restrictedBelowTheRoot(t, d)
	above := path.Dir(restricted)
	rootOwner := lister{"the root's owner", newID()}
	owner := lister{"the owner of " + above + ", above a restricted directory", newID()}
	token := write(t,
		relate(directory(blobfs.RootID), "owner", user(rootOwner.user)),
		relate(directory(loaded.Directories[above]), "owner", user(owner.user)))
	opts := lists.ListOptions{Freshness: atLeast(token)}

	terms := []string{"7", path.Base(restricted), "F12.tXt", "f1_", "%"}
	listers := []lister{{d.RootReader.Name, d.RootReader.User}, {"a caller with no grants", newID()}, rootOwner, owner}
	for _, r := range d.Readers {
		listers = append(listers, lister{r.Name, r.User})
	}

	var allNameOnly int
	matched := map[string]int{}
	for _, l := range listers {
		t.Run(l.name, func(t *testing.T) {
			a := items.answers(t, token, l.user)
			for _, term := range terms {
				want := items.matching(a, term)
				got, pages := walkSearch(t, service, counted, l.user, term, opts, want, a.lookups)
				if !slices.Equal(got, want) {
					t.Errorf("%q: entries\n%v\nwant\n%v", term, got, want)
				}
				if pagesWant := max(1, (len(want)+listPageSize-1)/listPageSize); pages != pagesWant {
					t.Errorf("%q: %d pages, want %d", term, pages, pagesWant)
				}
				nameOnly := 0
				for _, e := range got {
					if e.NameOnly {
						nameOnly++
					}
				}
				t.Logf("%q: %d entries, %d by name only, over %d pages", term, len(got), nameOnly, pages)
				allNameOnly += nameOnly
				matched[term] += len(got)
			}
		})
	}

	if allNameOnly == 0 {
		t.Error("no search found a directory by name only; the suite's data needs one")
	}
	for _, literal := range []string{"f1_", "%"} {
		if matched[literal] != 0 {
			t.Errorf("%q matched %d entries; no name in the suite's data holds it", literal, matched[literal])
		}
	}
	if matched["7"] <= matched[path.Base(restricted)] || matched["F12.tXt"] == 0 {
		t.Errorf("the terms matched %v; want 7 to match more than %s, and F12.tXt some", matched, path.Base(restricted))
	}

	t.Run("the empty term matches every name", func(t *testing.T) {
		for _, l := range []lister{{d.RootReader.Name, d.RootReader.User}, owner} {
			want := items.matching(items.answers(t, token, l.user), "")
			got, err := service.Search(t.Context(), l.user, "", lists.Page{Size: lists.MaxPageSize}, opts)
			if err != nil {
				t.Fatalf("%s: %v", l.name, err)
			}
			if got.Total != len(want) || !slices.Equal(got.Entries, want[:min(len(want), lists.MaxPageSize)]) {
				t.Errorf("%s: %d entries of a total of %d, want %d", l.name, len(got.Entries), got.Total, len(want))
			}
		}
	})

	most := d.Readers[len(d.Readers)-1]
	t.Run("a cap below the grants refuses the search", func(t *testing.T) {
		_, err := service.Search(t.Context(), most.User, "7", lists.Page{}, lists.ListOptions{Freshness: atLeast(token), MaxGrants: most.Grants - 1})
		if !errors.Is(err, lists.ErrTooManyGrants) {
			t.Errorf("%s with a cap of %d: %v, want ErrTooManyGrants", most.Name, most.Grants-1, err)
		}
	})

	t.Run("a cursor continues only the search that issued it", func(t *testing.T) {
		first, err := service.Search(t.Context(), rootOwner.user, "7", lists.Page{Size: 1}, opts)
		if err != nil || first.Next == "" {
			t.Fatalf("the root's owner's first page: next %q, %v; want a cursor", first.Next, err)
		}
		for _, tc := range []struct {
			name, caller, term string
		}{
			{"another term", rootOwner.user, "1"},
			{"another caller", d.RootReader.User, "7"},
		} {
			_, err := service.Search(t.Context(), tc.caller, tc.term, lists.Page{After: first.Next}, opts)
			if !errors.Is(err, lists.ErrCursor) {
				t.Errorf("%s: %v, want ErrCursor", tc.name, err)
			}
		}
		_, err = service.SharedWithMe(t.Context(), rootOwner.user, lists.Page{After: first.Next}, opts)
		if !errors.Is(err, lists.ErrCursor) {
			t.Errorf("shared with me after a search's cursor: %v, want ErrCursor", err)
		}
	})

	t.Run("a search without a token answers with minimize_latency", func(t *testing.T) {
		want := items.matching(items.answers(t, token, owner.user), path.Base(restricted))
		deadline := time.Now().Add(30 * time.Second)
		poll := time.NewTicker(100 * time.Millisecond)
		defer poll.Stop()
		for {
			got, err := service.Search(t.Context(), owner.user, path.Base(restricted), lists.Page{Size: lists.MaxPageSize}, lists.ListOptions{})
			if err != nil {
				t.Fatalf("%s: %v", owner.name, err)
			}
			if slices.Equal(got.Entries, want) && got.Total == len(want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s without a token: %d entries, want %d", owner.name, len(got.Entries), len(want))
			}
			<-poll.C
		}
	})
}
