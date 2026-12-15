package app

import (
	"context"
	"fmt"
	"io"
	"path"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/blobfs"

	"github.com/JaimeStill/spike-spicedb/internal/access"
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

var memberships = []struct {
	group   string
	subject *v1.SubjectReference
}{
	{"engineering", access.User("nora")},
	{"staff", access.Members("engineering")},
}

type grant struct {
	path     string
	relation string
	subject  *v1.SubjectReference
}

var grants = []grant{
	{"/", "owner", access.User("olivia")},
	{"/", "editor", access.User("eli")},
	{"/", "viewer", access.User("vera")},
	{"/projects", "viewer", access.Members("staff")},
	{"/projects/roadmap.md", "editor", access.User("finn")},
	{"/payroll", "owner", access.User("paula")},
	{"/payroll", "viewer", access.User("priya")},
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
	grant: grant{"/projects/roadmap.md", "editor", access.User("finn")},
	before: expectation{"Before a file's grant is revoked, its holder is allowed", []check{
		{"finn", "edit", "/projects/roadmap.md", allowed},
	}},
	after: expectation{"After it is revoked, the next check that carries the revoke's token refuses its holder", []check{
		{"finn", "edit", "/projects/roadmap.md", refused},
	}},
}

type scenario struct {
	tree   *tree.Service
	access *access.Service
	out    io.Writer
}

func (s *scenario) run(ctx context.Context) error {
	objects, structure, err := s.buildTree(ctx)
	if err != nil {
		return fmt.Errorf("build the tree: %w", err)
	}
	written, err := s.access.Touch(ctx, append(structure, assignments(objects)...))
	if err != nil {
		return fmt.Errorf("write the relationships: %w", err)
	}
	r := report{access: s.access, objects: objects, out: s.out}
	if err := r.matrix(ctx, written); err != nil {
		return err
	}
	for _, e := range append(expectations, revocation.before) {
		if err := r.check(ctx, written, e); err != nil {
			return err
		}
	}
	revoked, err := s.access.Delete(ctx, []*v1.Relationship{revocation.grant.relationship(objects)})
	if err != nil {
		return fmt.Errorf("revoke the grant: %w", err)
	}
	if err := r.check(ctx, revoked, revocation.after); err != nil {
		return err
	}
	return r.summarize()
}

func (s *scenario) buildTree(ctx context.Context) (map[string]*v1.ObjectReference, []*v1.Relationship, error) {
	objects := map[string]*v1.ObjectReference{"/": access.Object("directory", blobfs.RootID)}
	var structure []*v1.Relationship
	for _, d := range directories {
		parent := objects[path.Dir(d.path)]
		row, err := s.tree.EnsureDirectory(ctx, parent.ObjectId, path.Base(d.path))
		if err != nil {
			return nil, nil, fmt.Errorf("directory %s: %w", d.path, err)
		}
		directory := access.Object("directory", row.ID)
		objects[d.path] = directory
		structure = append(structure, access.Relate(directory, "parent", access.Itself(parent)))
		if d.restricted {
			if err := s.tree.Restrict(ctx, row.ID); err != nil {
				return nil, nil, fmt.Errorf("directory %s: %w", d.path, err)
			}
		} else {
			structure = append(structure, access.Relate(directory, "access_parent", access.Itself(parent)))
		}
	}
	for _, f := range files {
		parent := objects[path.Dir(f.path)]
		row, err := s.tree.EnsureFile(ctx, f.id, parent.ObjectId, path.Base(f.path))
		if err != nil {
			return nil, nil, fmt.Errorf("file %s: %w", f.path, err)
		}
		file := access.Object("file", row.ID)
		objects[f.path] = file
		structure = append(structure, access.Relate(file, "parent", access.Itself(parent)))
	}
	return objects, structure, nil
}

func assignments(objects map[string]*v1.ObjectReference) []*v1.Relationship {
	var assigned []*v1.Relationship
	for _, m := range memberships {
		assigned = append(assigned, access.Relate(access.Object("group", m.group), "member", m.subject))
	}
	for _, g := range grants {
		assigned = append(assigned, g.relationship(objects))
	}
	return assigned
}

func (g grant) relationship(objects map[string]*v1.ObjectReference) *v1.Relationship {
	return access.Relate(objects[g.path], g.relation, g.subject)
}

type report struct {
	access     *access.Service
	objects    map[string]*v1.ObjectReference
	out        io.Writer
	checked    int
	mismatched int
}

func (r *report) check(ctx context.Context, freshness *v1.ZedToken, e expectation) error {
	if _, err := fmt.Fprintln(r.out, e.rule); err != nil {
		return err
	}
	for _, c := range e.checks {
		got, err := r.access.Allowed(ctx, freshness, access.User(c.user), c.permission, r.objects[c.path])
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
