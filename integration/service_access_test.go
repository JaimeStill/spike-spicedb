//go:build integration

package integration_test

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/go-web-sdk/webtest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

type listedReference struct{ Kind, ID string }

type listedGrant struct {
	Holder, On listedReference
	Role       string
	ManageOnly bool `json:"manage_only"`
}

type accessPage struct {
	Items []listedGrant
	Size  int
	Total *int
	More  bool
	Next  string
}

func accessPath(item string, size int, cursor string) string {
	return fmt.Sprintf("%s/access?size=%d&cursor=%s", item, size, url.QueryEscape(cursor))
}

func (s *servedTree) accessPage(t *testing.T, caller, path string, size int, cursor string) accessPage {
	t.Helper()
	got := webtest.Decode[accessPage](t, s.as(t, caller, accessPath(s.paths[path], size, cursor)), http.StatusOK)
	if len(got.Items) > size || got.Size != size || got.More != (got.Next != "") || got.More && len(got.Items) != size || got.Total != nil {
		t.Fatalf("the access to %s, %d to a page: %+v", path, size, got)
	}
	return got
}

func (s *servedTree) accessTo(t *testing.T, caller, path string, size int) []listedGrant {
	t.Helper()
	var grants []listedGrant
	for cursor, more := "", true; more; {
		page := s.accessPage(t, caller, path, size, cursor)
		grants, cursor, more = append(grants, page.Items...), page.Next, page.More
	}
	return grants
}

type holders map[string]bool

func (h holders) among(grants []listedGrant) []listedGrant {
	return slices.DeleteFunc(slices.Clone(grants), func(g listedGrant) bool { return !h[g.Holder.ID] })
}

func expectGrants(t *testing.T, what string, got, want []listedGrant) {
	t.Helper()
	times := map[listedGrant]int{}
	for _, g := range got {
		times[g]++
	}
	for _, g := range want {
		times[g]--
	}
	for g, n := range times {
		if n != 0 {
			t.Errorf("%s lists %+v %d times more than wanted", what, g, n)
		}
	}
}

type sharedTree struct {
	*servedTree
	known                                holders
	editor, keeper, inner, member, staff string
	grants                               map[string][]listedGrant
}

func shareTree(t *testing.T) sharedTree {
	t.Helper()
	s := sharedTree{servedTree: serveTree(t), known: holders{}, grants: map[string][]listedGrant{},
		editor: newID(), keeper: newID(), inner: newID(), member: newID(), staff: newID()}
	resource := func(path string) access.Resource {
		if path == "/payroll/salaries.md" || path == "/projects/roadmap.md" {
			return access.Resource{Type: "file", ID: s.id(path)}
		}
		return directoryResource(s.id(path))
	}
	team := access.Subject{Type: "group", ID: s.staff, Relation: "member"}
	s.grant(t, access.Touch, access.Resource{Type: "group", ID: s.staff}, "member", userSubject(s.member))
	for _, g := range []struct {
		path, role string
		holder     access.Subject
	}{
		{"/", "owner", userSubject(s.owner)},
		{"/", "editor", userSubject(s.editor)},
		{"/", "viewer", userSubject(s.viewer)},
		{"/projects", "viewer", team},
		{"/payroll", "owner", userSubject(s.keeper)},
		{"/payroll", "viewer", userSubject(s.insider)},
		{"/payroll/salaries.md", "viewer", userSubject(s.fileReader)},
		{"/payroll/payslips", "viewer", userSubject(s.inner)},
	} {
		on := resource(g.path)
		s.grant(t, access.Touch, on, g.role, g.holder)
		s.known[g.holder.ID] = true
		s.grants[g.path] = append(s.grants[g.path], listedGrant{
			Holder: listedReference{g.holder.Type, g.holder.ID}, Role: g.role, On: listedReference{on.Type, on.ID},
		})
	}
	return s
}

func (s sharedTree) reaching(open []string, manageOnly ...string) []listedGrant {
	var want []listedGrant
	for _, path := range open {
		want = append(want, s.grants[path]...)
	}
	for _, path := range manageOnly {
		for _, g := range s.grants[path] {
			if g.Role == "owner" {
				g.ManageOnly = true
				want = append(want, g)
			}
		}
	}
	return want
}

func (s sharedTree) expectHoldersMay(t *testing.T, path string, item *v1.ObjectReference, grants []listedGrant) {
	t.Helper()
	opens, manages := map[string]bool{}, map[string]bool{}
	for _, g := range grants {
		opens[g.Holder.ID] = opens[g.Holder.ID] || !g.ManageOnly
		manages[g.Holder.ID] = manages[g.Holder.ID] || g.Role == "owner"
	}
	freshness := now(t)
	for id := range s.known {
		who := party{"the holder " + id, user(id)}
		if id == s.staff {
			who.ref = user(s.member)
		}
		for permission, listed := range map[string]bool{"open": opens[id], "manage": manages[id]} {
			want := refused
			if listed {
				want = allowed
			}
			if got := ask(t, freshness, who.ref, permission, item); got != want {
				t.Errorf("%s on %s by %s is %v, and the list says %v", permission, path, who.name, got, want)
			}
		}
	}
}

func TestTheServiceListsWhoHasAccess(t *testing.T) {
	t.Parallel()
	s := shareTree(t)
	expect := func(path string, item *v1.ObjectReference, want []listedGrant) {
		t.Helper()
		got := s.known.among(s.accessTo(t, s.owner, path, 1_000))
		expectGrants(t, path, got, want)
		s.expectHoldersMay(t, path, item, got)
	}
	projects, payroll, payslips := directory(s.id("/projects")), directory(s.id("/payroll")), directory(s.id("/payroll/payslips"))
	roadmap, salaries := file(s.id("/projects/roadmap.md")), file(s.id("/payroll/salaries.md"))
	december := file(s.id("/payroll/payslips/december.md"))

	expect("/", directory(s.id("/")), s.reaching([]string{"/"}))
	expect("/projects", projects, s.reaching([]string{"/projects", "/"}))
	expect("/projects/roadmap.md", roadmap, s.reaching([]string{"/projects", "/"}))
	expect("/payroll", payroll, s.reaching([]string{"/payroll"}, "/"))
	expect("/payroll/salaries.md", salaries, s.reaching([]string{"/payroll/salaries.md", "/payroll"}, "/"))
	expect("/payroll/payslips", payslips, s.reaching([]string{"/payroll/payslips", "/payroll"}, "/"))
	expect("/payroll/payslips/december.md", december, s.reaching([]string{"/payroll/payslips", "/payroll"}, "/"))

	s.change(t, s.owner, "/payroll/payslips", "restrict").Expect(t, http.StatusNoContent)
	expect("/payroll/payslips", payslips, s.reaching([]string{"/payroll/payslips"}, "/payroll", "/"))
	expect("/payroll/payslips/december.md", december, s.reaching([]string{"/payroll/payslips"}, "/payroll", "/"))

	s.change(t, s.owner, "/payroll", "unrestrict").Expect(t, http.StatusNoContent)
	expect("/payroll", payroll, s.reaching([]string{"/payroll", "/"}))
	expect("/payroll/payslips", payslips, s.reaching([]string{"/payroll/payslips"}, "/payroll", "/"))
}

func TestTheServiceRefusesToListWhoHasAccess(t *testing.T) {
	t.Parallel()
	const ok, forbidden, missing = http.StatusOK, http.StatusForbidden, http.StatusNotFound
	s := shareTree(t)
	s.paths["a missing directory"], s.paths["a missing file"] = aDirectory.path(newID()), aFile.path(newID())
	for path, want := range map[string]map[string]int{
		"/projects":                     {s.owner: ok, s.editor: forbidden, s.viewer: forbidden, s.member: forbidden, s.keeper: missing, s.stranger: missing},
		"/projects/roadmap.md":          {s.owner: ok, s.editor: forbidden, s.viewer: forbidden, s.member: forbidden, s.keeper: missing, s.stranger: missing},
		"/payroll":                      {s.owner: ok, s.keeper: ok, s.insider: forbidden, s.editor: missing, s.viewer: missing, s.stranger: missing},
		"/payroll/salaries.md":          {s.owner: ok, s.keeper: ok, s.fileReader: forbidden, s.editor: missing, s.stranger: missing},
		"a missing directory":           {s.owner: missing},
		"a missing file":                {s.owner: missing},
		"/payroll/payslips":             {s.owner: ok, s.keeper: ok, s.inner: forbidden, s.viewer: missing},
		"/payroll/payslips/december.md": {s.owner: ok, s.keeper: ok, s.inner: forbidden, s.viewer: missing},
	} {
		for caller, status := range want {
			s.as(t, caller, s.paths[path]+"/access").Expect(t, status)
		}
	}
}

func TestAnAccessListPagesAcrossResources(t *testing.T) {
	t.Parallel()
	s := shareTree(t)
	for range 3 {
		extra := newID()
		for _, path := range []string{"/payroll", "/payroll/payslips"} {
			s.grant(t, access.Touch, directoryResource(s.id(path)), "editor", userSubject(extra))
			s.grants[path] = append(s.grants[path], listedGrant{
				Holder: listedReference{"user", extra}, Role: "editor", On: listedReference{"directory", s.id(path)},
			})
		}
		s.known[extra] = true
	}
	want := s.reaching([]string{"/payroll/payslips", "/payroll"}, "/")
	for size := 1; size <= len(want)+1; size++ {
		got := s.accessTo(t, s.owner, "/payroll/payslips/december.md", size)
		expectGrants(t, fmt.Sprintf("a walk %d to a page", size), s.known.among(got), want)
		above := []string{s.id("/payroll/payslips"), s.id("/payroll"), s.id("/")}
		if !slices.IsSortedFunc(got, func(a, b listedGrant) int { return slices.Index(above, a.On.ID) - slices.Index(above, b.On.ID) }) {
			t.Errorf("a walk %d to a page isn't in order, nearest first: %+v", size, got)
		}
	}
}

func TestAnAccessListShowsAnAppliedChangeAtOnce(t *testing.T) {
	t.Parallel()
	s := shareTree(t)
	projects := directoryResource(s.id("/projects"))
	s.known[s.stranger] = true
	added := listedGrant{Holder: listedReference{"user", s.stranger}, Role: "editor", On: listedReference{"directory", projects.ID}}
	without := s.reaching([]string{"/projects", "/"})
	for range 5 {
		s.grant(t, access.Touch, projects, "editor", userSubject(s.stranger))
		expectGrants(t, "after a grant", s.known.among(s.accessTo(t, s.owner, "/projects", 1_000)), append(slices.Clone(without), added))
		s.grant(t, access.Delete, projects, "editor", userSubject(s.stranger))
		expectGrants(t, "after a revoke", s.known.among(s.accessTo(t, s.owner, "/projects", 1_000)), without)
	}
}

func TestAChangeBetweenTwoPagesOfAnAccessList(t *testing.T) {
	t.Parallel()
	const path = "/payroll/payslips"
	for name, c := range map[string]struct {
		between func(t *testing.T, s sharedTree)
		want    int
	}{
		"the caller may no longer share": {func(t *testing.T, s sharedTree) {
			s.grant(t, access.Delete, directoryResource(s.id("/payroll")), "owner", userSubject(s.keeper))
		}, http.StatusNotFound},
		"the caller may still open": {func(t *testing.T, s sharedTree) {
			s.grant(t, access.Touch, directoryResource(s.id("/payroll")), "viewer", userSubject(s.keeper))
			s.grant(t, access.Delete, directoryResource(s.id("/payroll")), "owner", userSubject(s.keeper))
		}, http.StatusForbidden},
		"the item is restricted": {func(t *testing.T, s sharedTree) {
			s.change(t, s.owner, path, "restrict").Expect(t, http.StatusNoContent)
		}, http.StatusConflict},
		"a directory above moves": {func(t *testing.T, s sharedTree) {
			expectVersion(t, s.move(t, s.owner, s.paths["/payroll"], firstVersion, s.id("/projects")), firstVersion+1)
		}, http.StatusConflict},
		"a directory beside it is restricted": {func(t *testing.T, s sharedTree) {
			s.change(t, s.owner, "/projects", "restrict").Expect(t, http.StatusNoContent)
		}, http.StatusOK},
		"a directory above is renamed": {func(t *testing.T, s sharedTree) {
			expectVersion(t, s.rename(t, s.keeper, s.paths["/payroll"], firstVersion, "wages"), firstVersion+1)
		}, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := shareTree(t)
			first := s.accessPage(t, s.keeper, path, 1, "")
			c.between(t, s)
			s.as(t, s.keeper, accessPath(s.paths[path], 1, first.Next)).Expect(t, c.want)
		})
	}
	t.Run("a cursor continues no other item's list", func(t *testing.T) {
		t.Parallel()
		s := shareTree(t)
		first := s.accessPage(t, s.keeper, path, 1, "")
		_ = s.as(t, s.keeper, accessPath(s.paths["/payroll"], 1, first.Next)).Problem(t, http.StatusBadRequest)
	})
	t.Run("a grant revoked after the list reached its directory is still shown", func(t *testing.T) {
		t.Parallel()
		s := shareTree(t)
		payroll := directoryResource(s.id("/payroll"))
		for range 2 {
			s.grant(t, access.Touch, payroll, "viewer", userSubject(newID()))
		}
		before := s.accessTo(t, s.keeper, "/payroll", 1_000)
		first := s.accessPage(t, s.keeper, "/payroll", 1, "")
		last := before[slices.IndexFunc(before, func(g listedGrant) bool { return g.ManageOnly })-1]
		s.grant(t, access.Delete, payroll, last.Role, userSubject(last.Holder.ID))
		rest := s.accessPage(t, s.keeper, "/payroll", 1_000, first.Next)
		if !slices.Contains(rest.Items, last) {
			t.Errorf("the page after lacks %+v", last)
		}
		if again := s.accessTo(t, s.keeper, "/payroll", 1_000); slices.Contains(again, last) {
			t.Errorf("a list begun again still holds %+v", last)
		}
	})
}
