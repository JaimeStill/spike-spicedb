package app

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"text/tabwriter"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
)

var permissions = []struct {
	name   string
	letter string
}{
	{"view", "v"},
	{"edit", "e"},
	{"manage", "m"},
}

type question struct {
	user       string
	permission string
	objectID   string
}

func (r *report) matrix(ctx context.Context, freshness *v1.ZedToken) error {
	users, paths := checkedUsers(), slices.Sorted(maps.Keys(r.objects))
	var items []*v1.CheckBulkPermissionsRequestItem
	for _, path := range paths {
		for _, u := range users {
			for _, p := range permissions {
				items = append(items, &v1.CheckBulkPermissionsRequestItem{
					Resource:   r.objects[path],
					Permission: p.name,
					Subject:    user(u),
				})
			}
		}
	}
	granted, err := r.access.allowedAmong(ctx, freshness, items)
	if err != nil {
		return fmt.Errorf("check every user's permissions: %w", err)
	}

	if _, err := fmt.Fprintln(r.out, "Each user's permissions, as SpiceDB answers them: v view, e edit, m manage"); err != nil {
		return err
	}
	table := tabwriter.NewWriter(r.out, 0, 0, 2, ' ', 0)
	writeRow(table, "", users)
	for _, path := range paths {
		cells := make([]string, len(users))
		for i, u := range users {
			for _, p := range permissions {
				if granted[question{u, p.name, r.objects[path].ObjectId}] {
					cells[i] += p.letter
				} else {
					cells[i] += "-"
				}
			}
		}
		writeRow(table, path, cells)
	}
	return table.Flush()
}

func checkedUsers() []string {
	var users []string
	for _, e := range expectations {
		for _, c := range e.checks {
			if !slices.Contains(users, c.user) {
				users = append(users, c.user)
			}
		}
	}
	return users
}

func writeRow(table io.Writer, label string, cells []string) {
	_, _ = fmt.Fprintf(table, "  %s", label)
	for _, cell := range cells {
		_, _ = fmt.Fprintf(table, "\t%s", cell)
	}
	_, _ = fmt.Fprintln(table)
}
