package sharing_test

import (
	"context"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
)

type engine struct {
	held      []access.Relationship
	err       error
	most      int
	freshness []access.Freshness
	asked     []access.Inspection
}

func (e *engine) ReadRelationships(_ context.Context, f access.Freshness, q access.Inspection) (access.RelationshipPage, error) {
	e.freshness, e.asked = append(e.freshness, f), append(e.asked, q)
	if e.err != nil {
		return access.RelationshipPage{}, e.err
	}
	var all []access.Relationship
	for _, r := range e.held {
		if r.Resource == q.Resource && (q.Relation == "" || q.Relation == r.Relation) {
			all = append(all, r)
		}
	}
	start, _ := strconv.Atoi(q.Token)
	end := min(start+q.Limit, len(all))
	page := access.RelationshipPage{Relationships: all[start:end]}
	if end-start == q.Limit {
		page.Token = strconv.Itoa(end)
	}
	return page, nil
}

func (e *engine) Limits() access.Limits { return access.Limits{MaxRelationships: max(e.most, 1)} }

func directory(id string) access.Resource { return access.Resource{Type: "directory", ID: id} }
func file(id string) access.Resource      { return access.Resource{Type: "file", ID: id} }
func user(id string) access.Subject       { return access.Subject{Type: "user", ID: id} }
func members(id string) access.Subject {
	return access.Subject{Type: "group", ID: id, Relation: "member"}
}

func relate(on access.Resource, relation string, subject access.Subject) access.Relationship {
	return access.Relationship{Resource: on, Relation: relation, Subject: subject}
}

type row struct {
	id         string
	restricted bool
}

func above(rows ...row) sqltest.Response {
	r := sqltest.Response{Columns: []string{"id", "restricted"}}
	for _, d := range rows {
		r.Rows = append(r.Rows, []driver.Value{d.id, d.restricted})
	}
	return r
}

func newService(t *testing.T, e *engine, responses ...sqltest.Response) (*sharing.Service, *sqltest.Recorder) {
	t.Helper()
	pool, recorder := sqltest.Open(t, responses...)
	s, err := sharing.New(sqlate.Wrap(pool, sqltest.Dialect{}), access.NewInspector(e))
	if err != nil {
		t.Fatal(err)
	}
	return s, recorder
}

func list(t *testing.T, e *engine, item access.Resource, page sharing.Page, tree sqltest.Response) (sharing.AccessList, error) {
	t.Helper()
	s, _ := newService(t, e, tree)
	return s.AccessList(t.Context(), item, page)
}

var (
	held = []access.Relationship{
		relate(file("plan"), "parent", access.Subject{Type: "directory", ID: "deep"}),
		relate(file("plan"), "viewer", user("finn")),
		relate(directory("deep"), "access_parent", access.Subject{Type: "directory", ID: "closed"}),
		relate(directory("deep"), "editor", members("staff")),
		relate(directory("deep"), "parent", access.Subject{Type: "directory", ID: "closed"}),
		relate(directory("closed"), "owner", user("paula")),
		relate(directory("closed"), "parent", access.Subject{Type: "directory", ID: "empty"}),
		relate(directory("closed"), "viewer", user("priya")),
		relate(directory("empty"), "access_parent", access.Subject{Type: "directory", ID: "root"}),
		relate(directory("empty"), "parent", access.Subject{Type: "directory", ID: "root"}),
		relate(directory("root"), "editor", user("eli")),
		relate(directory("root"), "owner", members("admins")),
		relate(directory("root"), "owner", user("olivia")),
		relate(directory("root"), "viewer", user("vera")),
		relate(directory("elsewhere"), "owner", user("stranger")),
	}
	deep, closed, empty, root = row{"deep", false}, row{"closed", true}, row{"empty", false}, row{"root", false}

	finn   = sharing.Grant{Holder: user("finn"), Role: sharing.RoleViewer, On: file("plan")}
	staff  = sharing.Grant{Holder: members("staff"), Role: sharing.RoleEditor, On: directory("deep")}
	paula  = sharing.Grant{Holder: user("paula"), Role: sharing.RoleOwner, On: directory("closed")}
	priya  = sharing.Grant{Holder: user("priya"), Role: sharing.RoleViewer, On: directory("closed")}
	eli    = sharing.Grant{Holder: user("eli"), Role: sharing.RoleEditor, On: directory("root")}
	admins = sharing.Grant{Holder: members("admins"), Role: sharing.RoleOwner, On: directory("root")}
	olivia = sharing.Grant{Holder: user("olivia"), Role: sharing.RoleOwner, On: directory("root")}
	vera   = sharing.Grant{Holder: user("vera"), Role: sharing.RoleViewer, On: directory("root")}
)

func manageOnly(g sharing.Grant) sharing.Grant {
	g.ManageOnly = true
	return g
}

func TestAnAccessListHoldsWhatReachesTheItemAtEveryPageSize(t *testing.T) {
	for name, c := range map[string]struct {
		item access.Resource
		tree []row
		want []sharing.Grant
	}{
		"a file beneath a restriction partway up": {
			file("plan"), []row{deep, closed, empty, root},
			[]sharing.Grant{finn, staff, paula, priya, manageOnly(admins), manageOnly(olivia)},
		},
		"a directory beneath one": {
			directory("deep"), []row{deep, closed, empty, root},
			[]sharing.Grant{staff, paula, priya, manageOnly(admins), manageOnly(olivia)},
		},
		"the restricted directory": {
			directory("closed"), []row{closed, empty, root},
			[]sharing.Grant{paula, priya, manageOnly(admins), manageOnly(olivia)},
		},
		"a restriction beneath another": {
			directory("deep"), []row{{"deep", true}, closed, empty, root},
			[]sharing.Grant{staff, manageOnly(paula), manageOnly(admins), manageOnly(olivia)},
		},
		"no restriction": {
			file("plan"), []row{deep, {"closed", false}, empty, root},
			[]sharing.Grant{finn, staff, paula, priya, eli, admins, olivia, vera},
		},
		"a directory with no grant of its own": {
			directory("empty"), []row{empty, root}, []sharing.Grant{eli, admins, olivia, vera},
		},
		"the root": {directory("root"), []row{root}, []sharing.Grant{eli, admins, olivia, vera}},
	} {
		for size := 1; size <= len(c.want)+1; size++ {
			for _, most := range []int{1, 3, 100} {
				t.Run(fmt.Sprintf("%s, %d to a page, %d to a read", name, size, most), func(t *testing.T) {
					e := &engine{held: held, most: most}
					var got []sharing.Grant
					page := sharing.Page{Size: size}
					for more := true; more; more = page.After != "" {
						list, err := list(t, e, c.item, page, above(c.tree...))
						if err != nil {
							t.Fatal(err)
						}
						if want := min(size, len(c.want)-len(got)); len(list.Grants) != want || want == 0 {
							t.Fatalf("a page after %d of %d holds %d, want %d", len(got), len(c.want), len(list.Grants), want)
						}
						got, page.After = append(got, list.Grants...), list.Next
					}
					if !slices.Equal(got, c.want) {
						t.Errorf("got\n%+v\nwant\n%+v", got, c.want)
					}
					for _, f := range e.freshness {
						if f != access.Consistent() {
							t.Errorf("a read at %+v, want fully consistent", f)
						}
					}
				})
			}
		}
	}
}

func TestAnAccessListReadsOnlyOwnersAboveARestriction(t *testing.T) {
	e := &engine{held: held, most: 100}
	if _, err := list(t, e, directory("deep"), sharing.Page{Size: 50}, above(deep, closed, empty, root)); err != nil {
		t.Fatal(err)
	}
	got := map[access.Resource]string{}
	for _, q := range e.asked {
		got[q.Resource] = q.Relation
	}
	want := map[access.Resource]string{directory("deep"): "", directory("closed"): "", directory("empty"): "owner", directory("root"): "owner"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the relations read are %v, want %v", got, want)
	}
}

func TestAnAccessListWithNoGrantsIsAnEmptyPage(t *testing.T) {
	got, err := list(t, &engine{}, directory("root"), sharing.Page{Size: 1}, above(root))
	if err != nil || len(got.Grants) != 0 || got.Next != "" {
		t.Errorf("got %+v, %v, want an empty last page", got, err)
	}
}

func TestACursorContinuesItsOwnListAlone(t *testing.T) {
	tree := []row{deep, closed, empty, root}
	e := &engine{held: held, most: 100}
	first, err := list(t, e, directory("deep"), sharing.Page{Size: 2}, above(tree...))
	if err != nil || first.Next == "" {
		t.Fatalf("the first page: %+v, %v", first, err)
	}
	body, err := base64.RawURLEncoding.DecodeString(string(first.Next))
	if err != nil {
		t.Fatal(err)
	}
	forge := func(old, replacement string) sharing.Cursor {
		if !strings.Contains(string(body), old) {
			t.Fatalf("the cursor %s lacks %s", body, old)
		}
		return sharing.Cursor(base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(body), old, replacement, 1))))
	}
	for name, c := range map[string]struct {
		item  access.Resource
		tree  []row
		after sharing.Cursor
		want  error
	}{
		"the same list":                 {directory("deep"), tree, first.Next, nil},
		"another item":                  {directory("closed"), tree[1:], first.Next, sharing.ErrCursor},
		"a file of the same id":         {file("deep"), tree, first.Next, sharing.ErrCursor},
		"a directory above moved":       {directory("deep"), []row{deep, closed, root}, first.Next, sharing.ErrTreeChanged},
		"a restriction above the first": {directory("deep"), []row{deep, closed, {"empty", true}, root}, first.Next, nil},
		"the item was restricted":       {directory("deep"), []row{{"deep", true}, closed, empty, root}, first.Next, sharing.ErrTreeChanged},
		"the restriction was lifted":    {directory("deep"), []row{deep, {"closed", false}, empty, root}, first.Next, sharing.ErrTreeChanged},
		"not base64":                    {directory("deep"), tree, "forged!", sharing.ErrCursor},
		"not a cursor":                  {directory("deep"), tree, "Zm9yZ2Vk", sharing.ErrCursor},
		"a place past the root":         {directory("deep"), tree, forge(`"p":1`, `"p":4`), sharing.ErrCursor},
		"a place before the item":       {directory("deep"), tree, forge(`"p":1`, `"p":-1`), sharing.ErrCursor},
		"another place":                 {directory("deep"), tree, forge(`"p":1`, `"p":2`), sharing.ErrCursor},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := list(t, e, c.item, sharing.Page{Size: 2, After: c.after}, above(c.tree...)); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}

func TestAnAccessListReportsWhyItFailed(t *testing.T) {
	down := errors.New("down")
	if _, err := list(t, &engine{err: down}, directory("root"), sharing.Page{Size: 1}, above(root)); !errors.Is(err, sharing.ErrUnanswered) || !errors.Is(err, down) {
		t.Errorf("the engine fails: got %v, want ErrUnanswered wrapping %v", err, down)
	}
	if _, err := list(t, &engine{err: access.ErrInvalidToken}, directory("root"), sharing.Page{Size: 1}, above(root)); !errors.Is(err, sharing.ErrCursor) {
		t.Errorf("the engine refuses its cursor: got %v, want ErrCursor", err)
	}
	if _, err := list(t, &engine{}, directory("gone"), sharing.Page{Size: 1}, above()); !errors.Is(err, sharing.ErrNotFound) {
		t.Errorf("a missing item: got %v, want ErrNotFound", err)
	}
	e := &engine{}
	if _, err := list(t, e, directory("root"), sharing.Page{Size: 1}, sqltest.Response{Err: down}); !errors.Is(err, down) || errors.Is(err, sharing.ErrUnanswered) {
		t.Errorf("PostgreSQL fails: got %v, want %v alone", err, down)
	}
	if len(e.asked) != 0 {
		t.Errorf("PostgreSQL fails: the engine was asked %+v, want nothing", e.asked)
	}
}

func TestVerifyPreparesWhatAnAccessListRuns(t *testing.T) {
	s, recorder := newService(t, &engine{}, above(root))
	if err := s.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
	prepared := recorder.SQL(sqltest.OpPrepare)
	if _, err := s.AccessList(t.Context(), directory("root"), sharing.Page{Size: 1}); err != nil {
		t.Fatal(err)
	}
	if ran := recorder.SQL(sqltest.OpQuery); len(ran) != 1 || !slices.Contains(prepared, ran[0]) {
		t.Errorf("the list ran %q, want one statement of those prepared: %q", ran, prepared)
	}
}

func TestNewRequiresItsInputs(t *testing.T) {
	pool, _ := sqltest.Open(t)
	for name, build := range map[string]func(){
		"sharing: New requires a DB":         func() { _, _ = sharing.New(nil, access.NewInspector(&engine{})) },
		"sharing: New requires an Inspector": func() { _, _ = sharing.New(sqlate.Wrap(pool, sqltest.Dialect{}), nil) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if got := recover(); got != name {
					t.Errorf("panic %v, want %q", got, name)
				}
			}()
			build()
		})
	}
}
