package measure_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/JaimeStill/spike-spicedb/internal/lists"
	"github.com/JaimeStill/spike-spicedb/internal/measure"
)

func entries(n int) []lists.Entry {
	es := make([]lists.Entry, n)
	for i := range es {
		es[i] = lists.Entry{ID: fmt.Sprintf("id-%05d", i), Name: fmt.Sprintf("n%05d", i), Kind: lists.KindFile}
	}
	return es
}

type pager struct {
	entries []lists.Entry
	total   int
	sizes   []int
}

func (p *pager) page(_ context.Context, page lists.Page) (lists.Listing, error) {
	p.sizes = append(p.sizes, page.Size)
	start := 0
	if page.After != "" {
		n, err := strconv.Atoi(string(page.After))
		if err != nil {
			return lists.Listing{}, err
		}
		start = n
	}
	end := min(start+page.Size, len(p.entries))
	l := lists.Listing{Entries: p.entries[start:end], Total: p.total}
	if end < len(p.entries) {
		l.Next = lists.Cursor(strconv.Itoa(end))
	}
	return l, nil
}

func listOf(es []lists.Entry) *pager {
	return &pager{entries: es, total: len(es)}
}

func TestCompareWalksEveryPageAtTheMaximumSize(t *testing.T) {
	want := entries(2*lists.MaxPageSize + 1)
	p := listOf(want)
	got := measure.Compare(t.Context(), want, p.page)
	if got != (measure.Compared{Pages: 3, Entries: len(want)}) {
		t.Errorf("got %+v, want 3 pages, %d entries, and no mismatch", got, len(want))
	}
	for i, size := range p.sizes {
		if size != lists.MaxPageSize {
			t.Errorf("page %d asked for %d entries, want %d", i+1, size, lists.MaxPageSize)
		}
	}
}

func TestCompareTakesAnEmptyListAsOnePage(t *testing.T) {
	got := measure.Compare(t.Context(), []lists.Entry{}, listOf(nil).page)
	if got != (measure.Compared{Pages: 1}) {
		t.Errorf("got %+v, want 1 page, no entries, and no mismatch", got)
	}
}

func TestCompareFindsEachMismatch(t *testing.T) {
	want := entries(lists.MaxPageSize + 10)
	nameOnly := entries(lists.MaxPageSize + 10)
	nameOnly[lists.MaxPageSize+3].NameOnly = true
	swapped := entries(lists.MaxPageSize + 10)
	swapped[1], swapped[2] = swapped[2], swapped[1]
	for _, c := range []struct {
		name     string
		list     func(context.Context, lists.Page) (lists.Listing, error)
		mismatch string
	}{
		{"a total off by one", (&pager{entries: want, total: len(want) + 1}).page, "page 1: total 1,011, want 1,010"},
		{"an entry marked name-only", listOf(nameOnly).page, "page 2, entry 4:"},
		{"two entries out of order", listOf(swapped).page, "page 1, entry 2:"},
		{"an entry missing", (&pager{entries: want[:len(want)-1], total: len(want)}).page, "1,009 entries, want 1,010"},
		{"an entry extra", (&pager{entries: entries(len(want) + 1), total: len(want)}).page, "page 2, entry 11:"},
		{"an error", func(context.Context, lists.Page) (lists.Listing, error) {
			return lists.Listing{}, errors.New("refused")
		}, "page 1: refused"},
		{"a cursor that never ends", func(context.Context, lists.Page) (lists.Listing, error) {
			return lists.Listing{Total: len(want), Next: "again"}, nil
		}, "3 pages for 1,010 entries, and the list goes on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := measure.Compare(t.Context(), want, c.list)
			if !strings.HasPrefix(got.Mismatch, c.mismatch) {
				t.Errorf("mismatch %q, want one starting %q", got.Mismatch, c.mismatch)
			}
		})
	}
}
