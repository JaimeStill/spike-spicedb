//go:build integration

package integration_test

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const (
	largeChildren = 5_100
	largeWriters  = 16
	openedEvery   = 3
)

func restrictedDirectories(t *testing.T, parentID string, n int) []child {
	t.Helper()
	children := make([]child, n)
	errs := make([]error, n)
	next := make(chan int)
	var wg sync.WaitGroup
	for range largeWriters {
		wg.Go(func() {
			for i := range next {
				row, err := records.EnsureDirectory(t.Context(), parentID, fmt.Sprintf("r%05d", i))
				if err == nil {
					err = records.Restrict(t.Context(), records.DB(), row.ID)
				}
				errs[i] = err
				children[i] = child{entry: lists.Entry{ID: row.ID, Name: row.Name, Kind: lists.KindDirectory}, restricted: true}
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("restricted directory %d: %v", i, err)
		}
	}
	return children
}

func TestADirectoryPastOneBulkCheckListsWhole(t *testing.T) {
	t.Parallel()
	service, err := lists.New(records.DB(), access.New(provider))
	if err != nil {
		t.Fatal(err)
	}
	large, err := records.EnsureDirectory(t.Context(), blobfs.RootID, newID())
	if err != nil {
		t.Fatal(err)
	}
	tr := listedTree{children: map[string][]child{large.ID: restrictedDirectories(t, large.ID, largeChildren)}}

	owner, viewer := newID(), newID()
	relationships := []*v1.Relationship{
		relate(directory(large.ID), "owner", user(owner)),
		relate(directory(large.ID), "viewer", user(viewer)),
	}
	granted := 0
	for i, c := range tr.children[large.ID] {
		d := directory(c.entry.ID)
		relationships = append(relationships, placed(d, directory(large.ID))...)
		if i%openedEvery == 0 {
			granted++
			relationships = append(relationships, relate(d, "viewer", user(owner)), relate(d, "viewer", user(viewer)))
		}
	}
	var token *v1.ZedToken
	for batch := range slices.Chunk(relationships, provider.Limits().MaxUpdates) {
		token = write(t, batch...)
	}

	for _, tc := range []struct {
		name             string
		user             string
		opened, nameOnly int
	}{
		{"an owner above opens its grants and sees the rest by name only", owner, granted, largeChildren - granted},
		{"a viewer above opens its grants, and the rest are hidden", viewer, granted, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tr.expected(t, token, user(tc.user), large.ID)
			nameOnly := 0
			for _, e := range want {
				if e.NameOnly {
					nameOnly++
				}
			}
			if len(want)-nameOnly != tc.opened || nameOnly != tc.nameOnly {
				t.Fatalf("SpiceDB's checks open %d and name %d, want %d and %d", len(want)-nameOnly, nameOnly, tc.opened, tc.nameOnly)
			}
			var got []lists.Entry
			page := lists.Page{Size: lists.MaxPageSize}
			for {
				listing, err := service.DirectoryPage(t.Context(), tc.user, large.ID, page, lists.ListOptions{Freshness: atLeast(token)})
				if err != nil {
					t.Fatalf("after %d entries: %v", len(got), err)
				}
				if listing.Total != len(want) {
					t.Errorf("after %d entries: total %d, want %d", len(got), listing.Total, len(want))
				}
				got = append(got, listing.Entries...)
				if listing.Next == "" || len(got) > len(want) {
					break
				}
				page.After = listing.Next
			}
			if !slices.Equal(got, want) {
				t.Errorf("%d entries, want the %d SpiceDB's checks give, in order", len(got), len(want))
			}
		})
	}
}
