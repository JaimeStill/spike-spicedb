package app

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"text/tabwriter"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"

	"github.com/JaimeStill/spike-spicedb/internal/access"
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
	users, paths := namedUsers(), slices.Sorted(maps.Keys(r.objects))
	var items []*v1.CheckBulkPermissionsRequestItem
	for _, path := range paths {
		for _, u := range users {
			for _, p := range permissions {
				items = append(items, &v1.CheckBulkPermissionsRequestItem{
					Resource:   r.objects[path],
					Permission: p.name,
					Subject:    access.User(u),
				})
			}
		}
	}
	answers, err := r.access.AllowedAmong(ctx, freshness, items)
	if err != nil {
		return fmt.Errorf("check every user's permissions: %w", err)
	}
	granted := make(map[question]bool, len(items))
	for i, item := range items {
		granted[question{item.Subject.Object.ObjectId, item.Permission, item.Resource.ObjectId}] = answers[i]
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

func namedUsers() []string {
	var named []string
	for _, e := range expectations {
		for _, c := range e.checks {
			named = append(named, c.user)
		}
	}
	var subjects []*v1.SubjectReference
	for _, m := range memberships {
		subjects = append(subjects, m.subject)
	}
	for _, g := range grants {
		subjects = append(subjects, g.subject)
	}
	for _, s := range subjects {
		if s.Object.ObjectType == "user" {
			named = append(named, s.Object.ObjectId)
		}
	}
	var users []string
	for _, u := range named {
		if !slices.Contains(users, u) {
			users = append(users, u)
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
