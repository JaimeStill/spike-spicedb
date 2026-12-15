package measure

import (
	"cmp"
	"context"
	"fmt"
	"io"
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
	checks    []spotCheck
}

type spotCheck struct {
	label    string
	err      error
	shared   int
	granted  int
	searched int
	opened   int
	nameOnly int
}

func (c spotCheck) holds() bool {
	return c.err == nil && c.shared == c.granted && c.searched == c.opened+c.nameOnly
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

	items := s.items()
	refs := make([]*v1.ObjectReference, len(items))
	for i, it := range items {
		refs[i] = it.ref
	}
	for _, r := range s.readers() {
		c, err := s.spotCheck(ctx, r, items, refs)
		if err != nil {
			return verdict{}, fmt.Errorf("%s: %w", r.label, err)
		}
		v.checks = append(v.checks, c)
	}
	return v, nil
}

func (s *session) spotCheck(ctx context.Context, r reader, items []item, refs []*v1.ObjectReference) (spotCheck, error) {
	c := spotCheck{label: r.label}
	opts := lists.ListOptions{Freshness: s.loaded.Token}
	shared, err := s.lister.SharedWithMe(ctx, r.user, lists.Page{}, opts)
	if err != nil {
		c.err = fmt.Errorf("shared with me: %w", err)
		return c, nil
	}
	searched, err := s.lister.Search(ctx, r.user, "", lists.Page{}, opts)
	if err != nil {
		c.err = fmt.Errorf("search: %w", err)
		return c, nil
	}
	c.shared, c.searched = shared.Total, searched.Total

	granted, err := s.bulk(ctx, r.user, "granted", refs)
	if err != nil {
		return spotCheck{}, err
	}
	opened, err := s.bulk(ctx, r.user, "open", refs)
	if err != nil {
		return spotCheck{}, err
	}
	var restricted []*v1.ObjectReference
	for i, it := range items {
		if granted[i] {
			c.granted++
		}
		if opened[i] {
			c.opened++
		} else if it.restricted {
			restricted = append(restricted, it.ref)
		}
	}
	managed, err := s.bulk(ctx, r.user, "manage", restricted)
	if err != nil {
		return spotCheck{}, err
	}
	for _, yes := range managed {
		if yes {
			c.nameOnly++
		}
	}
	return c, nil
}

type item struct {
	ref        *v1.ObjectReference
	restricted bool
}

func (s *session) items() []item {
	items := []item{{ref: access.Object("directory", blobfs.RootID)}}
	for _, dir := range s.data.Directories {
		items = append(items, item{ref: access.Object("directory", s.loaded.Directories[dir.Path]), restricted: dir.Restricted})
	}
	for _, f := range s.data.Files {
		items = append(items, item{ref: access.Object("file", f.ID)})
	}
	return items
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
		if c.err != nil {
			lines = append(lines, fmt.Sprintf("  (b) %s: %s: %v", result, c.label, c.err))
			continue
		}
		lines = append(lines, fmt.Sprintf("  (b) %s: %s: shared with me totals %s, and %s items check granted; search \"\" totals %s, and %s items check open, %s restricted directories manage without open",
			result, c.label, count(c.shared), count(c.granted), count(c.searched), count(c.opened), count(c.nameOnly)))
	}
	_, err := io.WriteString(w, strings.Join(lines, "\n")+"\n")
	return err
}
