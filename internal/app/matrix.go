package app

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"text/tabwriter"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

var permissions = []struct {
	name   string
	letter string
}{
	{"view", "v"},
	{"edit", "e"},
	{"manage", "m"},
}

func (r *report) matrix(ctx context.Context, freshness access.Freshness) error {
	users, paths := namedUsers(), slices.Sorted(maps.Keys(r.objects))
	var evaluations []access.Evaluation
	for _, path := range paths {
		for _, u := range users {
			for _, p := range permissions {
				evaluations = append(evaluations, r.question(u, p.name, path))
			}
		}
	}
	answers, err := r.authority.Evaluations(ctx, freshness, evaluations)
	if err != nil {
		return fmt.Errorf("check every user's permissions: %w", err)
	}
	granted := make(map[access.Evaluation]bool, len(evaluations))
	for i, e := range evaluations {
		granted[e] = answers[i]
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
				if granted[r.question(u, p.name, path)] {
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
	var subjects []access.Subject
	for _, m := range memberships {
		subjects = append(subjects, m.subject)
	}
	for _, g := range grants {
		subjects = append(subjects, g.subject)
	}
	for _, s := range subjects {
		if s.Type == "user" {
			named = append(named, s.ID)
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
