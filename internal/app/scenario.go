package app

import (
	"context"
	"fmt"
	"io"
	"path"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

var directories = []struct {
	path       string
	restricted bool
}{
	{path: "/projects"},
	{path: "/payroll", restricted: true},
	{path: "/payroll/payslips"},
}

var files = []struct {
	path string
	id   string
}{
	{"/handbook.md", "01a275db-9cde-7661-b15d-b6ccfb021ce9"},
	{"/projects/roadmap.md", "01a275db-9cfb-7288-862b-2ce676c4a720"},
	{"/payroll/salaries.md", "01a275db-9d15-7737-aab5-8b148338e9ff"},
	{"/payroll/payslips/december.md", "01a275db-9d2e-70a4-ac85-90dc5cc3327a"},
}

var groupNames = []string{"engineering", "staff"}

var memberships = []struct {
	group   string
	subject access.Subject
}{
	{"engineering", user("nora")},
	{"staff", members("engineering")},
}

func user(id string) access.Subject {
	return access.Subject{Type: "user", ID: id}
}

func members(group string) access.Subject {
	return access.Subject{Type: "group", ID: group, Relation: "member"}
}

func itself(r access.Resource) access.Subject {
	return access.Subject{Type: r.Type, ID: r.ID}
}

type grant struct {
	path     string
	relation string
	subject  access.Subject
}

var grants = []grant{
	{"/", "owner", user("olivia")},
	{"/", "editor", user("eli")},
	{"/", "viewer", user("vera")},
	{"/projects", "viewer", members("staff")},
	{"/projects/roadmap.md", "editor", user("finn")},
	{"/payroll", "owner", user("paula")},
	{"/payroll", "viewer", user("priya")},
}

type check struct {
	user       string
	permission string
	path       string
	expected   answer
}

type answer bool

const (
	allowed answer = true
	refused answer = false
)

func (a answer) String() string {
	if a == allowed {
		return "allowed"
	}
	return "refused"
}

type expectation struct {
	rule   string
	checks []check
}

var expectations = []expectation{
	{"A reader inherits its access from the directory above", []check{
		{"vera", "view", "/", allowed},
		{"vera", "view", "/projects", allowed},
		{"vera", "view", "/handbook.md", allowed},
		{"vera", "view", "/projects/roadmap.md", allowed},
		{"vera", "edit", "/projects", refused},
		{"vera", "edit", "/projects/roadmap.md", refused},
		{"eli", "edit", "/projects/roadmap.md", allowed},
		{"eli", "manage", "/projects/roadmap.md", refused},
	}},
	{"A member of a nested group reads what the outer group was granted", []check{
		{"nora", "view", "/projects", allowed},
		{"nora", "view", "/projects/roadmap.md", allowed},
		{"nora", "view", "/", refused},
		{"nora", "view", "/handbook.md", refused},
	}},
	{"A grant on a file reaches that file alone", []check{
		{"finn", "edit", "/projects/roadmap.md", allowed},
		{"finn", "view", "/projects", refused},
		{"finn", "view", "/handbook.md", refused},
	}},
	{"A restricted directory refuses an inherited reader and editor", []check{
		{"vera", "view", "/payroll", refused},
		{"vera", "view", "/payroll/salaries.md", refused},
		{"vera", "view", "/payroll/payslips", refused},
		{"vera", "view", "/payroll/payslips/december.md", refused},
		{"eli", "edit", "/payroll", refused},
		{"eli", "edit", "/payroll/salaries.md", refused},
	}},
	{"A restricted directory admits its own", []check{
		{"priya", "view", "/payroll", allowed},
		{"priya", "view", "/payroll/salaries.md", allowed},
		{"priya", "view", "/payroll/payslips", allowed},
		{"priya", "view", "/payroll/payslips/december.md", allowed},
		{"priya", "view", "/", refused},
		{"paula", "edit", "/payroll/payslips/december.md", allowed},
		{"paula", "manage", "/", refused},
	}},
	{"An owner above a restricted directory manages it and can't read it", []check{
		{"olivia", "view", "/projects/roadmap.md", allowed},
		{"olivia", "manage", "/payroll", allowed},
		{"olivia", "manage", "/payroll/salaries.md", allowed},
		{"olivia", "manage", "/payroll/payslips/december.md", allowed},
		{"olivia", "view", "/payroll", refused},
		{"olivia", "edit", "/payroll", refused},
		{"olivia", "view", "/payroll/salaries.md", refused},
		{"olivia", "view", "/payroll/payslips/december.md", refused},
	}},
}

var revocation = struct {
	grant  grant
	before expectation
	after  expectation
}{
	grant: grant{"/projects/roadmap.md", "editor", user("finn")},
	before: expectation{"Before a file's grant is revoked, its holder is allowed", []check{
		{"finn", "edit", "/projects/roadmap.md", allowed},
	}},
	after: expectation{"After it is revoked, the next check that carries the revoke's token refuses its holder", []check{
		{"finn", "edit", "/projects/roadmap.md", refused},
	}},
}

type scenario struct {
	tree          *tree.Service
	groups        *groups.Service
	authority     *access.Authority
	relationships *access.Relationships
	out           io.Writer
}

func (s *scenario) run(ctx context.Context) error {
	objects, structure, err := s.buildTree(ctx)
	if err != nil {
		return fmt.Errorf("build the tree: %w", err)
	}
	ids, err := s.recordGroups(ctx)
	if err != nil {
		return fmt.Errorf("record the groups: %w", err)
	}
	if err := s.recordNesting(ctx, ids); err != nil {
		return fmt.Errorf("record which groups are nested: %w", err)
	}
	written, err := s.write(ctx, access.Touch, append(structure, assignments(objects, ids)...)...)
	if err != nil {
		return fmt.Errorf("write the relationships: %w", err)
	}
	r := report{authority: s.authority, objects: objects, out: s.out}
	if err := r.matrix(ctx, access.AtLeast(written)); err != nil {
		return err
	}
	for _, e := range append(expectations, revocation.before) {
		if err := r.check(ctx, access.AtLeast(written), e); err != nil {
			return err
		}
	}
	revoked, err := s.write(ctx, access.Delete, revocation.grant.relationship(objects, ids))
	if err != nil {
		return fmt.Errorf("revoke the grant: %w", err)
	}
	if err := r.check(ctx, access.AtLeast(revoked), revocation.after); err != nil {
		return err
	}
	return r.summarize()
}

func (s *scenario) write(ctx context.Context, operation access.Operation, relationships ...access.Relationship) (string, error) {
	updates := make([]access.Update, len(relationships))
	for i, r := range relationships {
		updates[i] = access.Update{Operation: operation, Relationship: r}
	}
	return s.relationships.Write(ctx, access.Write{Updates: updates})
}

func (s *scenario) recordGroups(ctx context.Context) (map[string]string, error) {
	ids := map[string]string{}
	for _, name := range groupNames {
		g, err := s.groups.Ensure(ctx, name)
		if err != nil {
			return nil, err
		}
		ids[name] = g.ID
	}
	return ids, nil
}

func (s *scenario) recordNesting(ctx context.Context, ids map[string]string) error {
	for _, m := range memberships {
		if m.subject.Type != "group" {
			continue
		}
		if err := s.groups.EnsureNested(ctx, ids[m.group], ids[m.subject.ID]); err != nil {
			return err
		}
	}
	return nil
}

func (s *scenario) buildTree(ctx context.Context) (map[string]access.Resource, []access.Relationship, error) {
	objects := map[string]access.Resource{"/": {Type: "directory", ID: blobfs.RootID}}
	var structure []access.Relationship
	for _, d := range directories {
		parent := objects[path.Dir(d.path)]
		row, err := s.tree.EnsureDirectory(ctx, parent.ID, path.Base(d.path))
		if err != nil {
			return nil, nil, fmt.Errorf("directory %s: %w", d.path, err)
		}
		directory := access.Resource{Type: "directory", ID: row.ID}
		objects[d.path] = directory
		structure = append(structure, access.Relationship{Resource: directory, Relation: "parent", Subject: itself(parent)})
		if d.restricted {
			if err := s.tree.Restrict(ctx, s.tree.DB(), row.ID); err != nil {
				return nil, nil, fmt.Errorf("directory %s: %w", d.path, err)
			}
		} else {
			structure = append(structure, access.Relationship{Resource: directory, Relation: "access_parent", Subject: itself(parent)})
		}
	}
	for _, f := range files {
		parent := objects[path.Dir(f.path)]
		row, err := s.tree.EnsureFile(ctx, f.id, parent.ID, path.Base(f.path))
		if err != nil {
			return nil, nil, fmt.Errorf("file %s: %w", f.path, err)
		}
		file := access.Resource{Type: "file", ID: row.ID}
		objects[f.path] = file
		structure = append(structure, access.Relationship{Resource: file, Relation: "parent", Subject: itself(parent)})
	}
	return objects, structure, nil
}

func assignments(objects map[string]access.Resource, groupIDs map[string]string) []access.Relationship {
	var assigned []access.Relationship
	for _, m := range memberships {
		assigned = append(assigned, access.Relationship{
			Resource: access.Resource{Type: "group", ID: groupIDs[m.group]},
			Relation: "member",
			Subject:  identified(m.subject, groupIDs),
		})
	}
	for _, g := range grants {
		assigned = append(assigned, g.relationship(objects, groupIDs))
	}
	return assigned
}

func (g grant) relationship(objects map[string]access.Resource, groupIDs map[string]string) access.Relationship {
	return access.Relationship{Resource: objects[g.path], Relation: g.relation, Subject: identified(g.subject, groupIDs)}
}

func identified(s access.Subject, groupIDs map[string]string) access.Subject {
	if s.Type == "group" {
		s.ID = groupIDs[s.ID]
	}
	return s
}

type report struct {
	authority  *access.Authority
	objects    map[string]access.Resource
	out        io.Writer
	checked    int
	mismatched int
}

func (r *report) question(caller, permission, path string) access.Evaluation {
	return access.Evaluation{
		Subject:  user(caller),
		Action:   access.Action{Name: permission},
		Resource: r.objects[path],
	}
}

func (r *report) check(ctx context.Context, freshness access.Freshness, e expectation) error {
	if _, err := fmt.Fprintln(r.out, e.rule); err != nil {
		return err
	}
	for _, c := range e.checks {
		got, err := r.authority.Evaluate(ctx, freshness, r.question(c.user, c.permission, c.path))
		if err != nil {
			return fmt.Errorf("check %s %s %s: %w", c.user, c.permission, c.path, err)
		}
		actual, result := answer(got), "ok"
		r.checked++
		if actual != c.expected {
			result = "MISMATCH"
			r.mismatched++
		}
		if _, err := fmt.Fprintf(r.out, "  %-8s  %-6s  %-6s  %-29s  expected %s, actual %s\n",
			result, c.user, c.permission, c.path, c.expected, actual); err != nil {
			return err
		}
	}
	return nil
}

func (r *report) summarize() error {
	if r.mismatched > 0 {
		return fmt.Errorf("%d of %d checks gave an unexpected answer", r.mismatched, r.checked)
	}
	_, err := fmt.Fprintf(r.out, "%d checks, every answer as expected\n", r.checked)
	return err
}
