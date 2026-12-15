package measure

import (
	"context"
	"fmt"

	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

// Compared is what Compare found on one list: the Pages it walked, the
// Entries the pages held, and the first Mismatch with what was wanted,
// empty when the list equals it.
type Compared struct {
	Pages    int
	Entries  int
	Mismatch string
}

// Compare walks a list from its first page through each page's Next, asking
// page for lists.MaxPageSize entries at a time, and compares the total of
// every page with the length of want and the entries, in order, with want.
// An error from page is a mismatch, and so is a walk past the pages want
// takes and one more.
func Compare(ctx context.Context, want []lists.Entry, page func(context.Context, lists.Page) (lists.Listing, error)) Compared {
	var c Compared
	mismatch := func(format string, args ...any) {
		if c.Mismatch == "" {
			c.Mismatch = fmt.Sprintf(format, args...)
		}
	}
	limit := len(want)/lists.MaxPageSize + 2
	next := lists.Page{Size: lists.MaxPageSize}
	for {
		got, err := page(ctx, next)
		c.Pages++
		if err != nil {
			mismatch("page %d: %v", c.Pages, err)
			return c
		}
		if got.Total != len(want) {
			mismatch("page %d: total %s, want %s", c.Pages, count(got.Total), count(len(want)))
		}
		if len(got.Entries) > lists.MaxPageSize {
			mismatch("page %d: %s entries, above the size %s", c.Pages, count(len(got.Entries)), count(lists.MaxPageSize))
		}
		for i, e := range got.Entries {
			at := c.Entries + i
			switch {
			case at >= len(want):
				mismatch("page %d, entry %d: %+v, past the %s wanted", c.Pages, i+1, e, count(len(want)))
			case e != want[at]:
				mismatch("page %d, entry %d: %+v, want %+v", c.Pages, i+1, e, want[at])
			}
		}
		c.Entries += len(got.Entries)
		if got.Next == "" {
			break
		}
		if c.Pages >= limit {
			mismatch("%d pages for %s entries, and the list goes on", c.Pages, count(len(want)))
			return c
		}
		next.After = got.Next
	}
	if c.Entries < len(want) {
		mismatch("%s entries, want %s", count(c.Entries), count(len(want)))
	}
	return c
}
