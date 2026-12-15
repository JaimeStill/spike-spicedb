package access

import (
	"context"
	"fmt"
	"slices"
)

// Gather follows the search from its first page along each page's token
// until the token runs out, at search.Limit on every page, and returns each
// id it found once, sorted in ascending order. It ignores search.Token. A
// limit is refused as [Authority.Search] refuses it, and a most below 1 is an
// error; neither calls the provider. At exactly most distinct ids Gather
// returns them all; at the first page that takes it past most, it stops and
// refuses with [ErrOverCap]. A provider's error comes back wrapped.
func (a *Authority) Gather(ctx context.Context, freshness Freshness, search Search, most int) ([]string, error) {
	if most < 1 {
		return nil, fmt.Errorf("access: gather cap %d is below 1", most)
	}
	seen := map[string]bool{}
	search.Token = ""
	for {
		page, err := a.Search(ctx, freshness, search)
		if err != nil {
			return nil, fmt.Errorf("access: gather after %d ids: %w", len(seen), err)
		}
		for _, id := range page.IDs {
			seen[id] = true
		}
		if len(seen) > most {
			return nil, fmt.Errorf("%w: more than %d ids", ErrOverCap, most)
		}
		if page.Token == "" {
			break
		}
		search.Token = page.Token
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}
