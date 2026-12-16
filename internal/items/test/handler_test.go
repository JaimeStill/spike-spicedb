package items_test

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
)

const (
	callerID    = "olivia"
	parentID    = "01a2b3c4-0000-4000-8000-0000000000d0"
	directoryID = "01a2b3c4-0000-4000-8000-0000000000d1"
	childID     = "01a2b3c4-0000-4000-8000-0000000000d2"
	fileID      = "01a2b3c4-0000-4000-8000-0000000000f1"
	groupID     = "01a2b3c4-0000-4000-8000-0000000000a1"

	directoryVersion = int64(3)
	fileVersion      = int64(5)
)

type read struct {
	freshness  access.Freshness
	subject    access.Subject
	permission string
	on         string
}

type engine struct {
	allowed map[string]bool
	found   []string
	held    []access.Relationship
	err     error
	failAt  string
	reads   []read
}

const relationshipsRead = "relationships"

func (e *engine) ReadRelationships(_ context.Context, f access.Freshness, q access.Inspection) (access.RelationshipPage, error) {
	_, err := e.answer(f, access.Subject{}, relationshipsRead, q.Resource.Type+":"+q.Resource.ID)
	return access.RelationshipPage{Relationships: e.held}, err
}

func (e *engine) answer(freshness access.Freshness, subject access.Subject, permission, on string) (bool, error) {
	e.reads = append(e.reads, read{freshness, subject, permission, on})
	if e.err != nil && (e.failAt == "" || e.failAt == permission) {
		return false, e.err
	}
	return e.allowed[permission], nil
}

func (e *engine) Evaluate(_ context.Context, f access.Freshness, q access.Evaluation) (bool, error) {
	return e.answer(f, q.Subject, q.Action.Name, q.Resource.Type+":"+q.Resource.ID)
}

func (e *engine) Evaluations(_ context.Context, f access.Freshness, qs []access.Evaluation) ([]bool, error) {
	answers := make([]bool, len(qs))
	for i, q := range qs {
		var err error
		if answers[i], err = e.answer(f, q.Subject, q.Action.Name, q.Resource.Type+":"+q.Resource.ID); err != nil {
			return nil, err
		}
	}
	return answers, nil
}

func (e *engine) Search(_ context.Context, f access.Freshness, q access.Search) (access.Page, error) {
	_, err := e.answer(f, q.Subject, q.Action.Name, q.ResourceType)
	return access.Page{IDs: e.found}, err
}

func (e *engine) Limits() access.Limits {
	return access.Limits{MaxSearch: 1_000, MaxRelationships: 1_000}
}

func serve(t *testing.T, e *engine, target string, responses ...sqltest.Response) (*httptest.ResponseRecorder, *sqltest.Recorder) {
	t.Helper()
	return send(t, e, &store{}, http.MethodGet, target, responses...)
}

func send(t *testing.T, e *engine, st *store, method, target string, responses ...sqltest.Response) (*httptest.ResponseRecorder, *sqltest.Recorder) {
	t.Helper()
	return sendRequest(t, e, st, httptest.NewRequestWithContext(t.Context(), method, target, nil), responses...)
}

func newService(t *testing.T, e *engine, st *store, responses ...sqltest.Response) (*items.Service, *sqltest.Recorder) {
	t.Helper()
	pool, recorder := sqltest.Open(t, responses...)
	recorder.FailCommit = st.commitErr
	db := sqlate.Wrap(pool, sqltest.Dialect{})
	authority := access.New(e)
	lister, err := lists.New(db, authority)
	if err != nil {
		t.Fatal(err)
	}
	sharer, err := sharing.New(db, access.NewInspector(e))
	if err != nil {
		t.Fatal(err)
	}
	known, err := groups.New(db)
	if err != nil {
		t.Fatal(err)
	}
	service, err := items.New(items.Dependencies{
		DB: db, Authority: authority, Lists: lister, Changes: st.changes(db), Groups: known, Sharing: sharer,
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, recorder
}

func sendRequest(t *testing.T, e *engine, st *store, r *http.Request, responses ...sqltest.Response) (*httptest.ResponseRecorder, *sqltest.Recorder) {
	t.Helper()
	return sendLogging(t, io.Discard, e, st, r, responses...)
}

func sendLogging(t *testing.T, log io.Writer, e *engine, st *store, r *http.Request, responses ...sqltest.Response) (*httptest.ResponseRecorder, *sqltest.Recorder) {
	t.Helper()
	service, recorder := newService(t, e, st, responses...)
	logger := slog.New(slog.NewTextHandler(log, nil))
	api := web.NewGroup("/api")
	api.Use(identity.NewDevelopment(logger).Middleware)
	for _, g := range items.Routes(service, items.Sweepers{Items: st, Groups: groupSweeper{st}}, logger) {
		api.Mount(g)
	}
	router := web.NewRouter()
	router.Mount(web.NewModule(api))
	r.Header.Set(identity.Header, callerID)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w, recorder
}

func directoryRow(restricted bool) sqltest.Response {
	return sqltest.Response{
		Columns: []string{"id", "parent_id", "name", "version", "restricted"},
		Rows:    [][]driver.Value{{directoryID, parentID, "payroll", directoryVersion, restricted}},
	}
}

func fileRow() sqltest.Response {
	return sqltest.Response{
		Columns: []string{"id", "directory_id", "name", "version", "content_type", "size"},
		Rows:    [][]driver.Value{{fileID, directoryID, "salaries.md", fileVersion, "text/markdown", int64(42)}},
	}
}

func noRow(r sqltest.Response) sqltest.Response {
	r.Rows = nil
	return r
}

func restrictedChildren(ids ...string) sqltest.Response {
	r := sqltest.Response{Columns: []string{"id"}}
	for _, id := range ids {
		r.Rows = append(r.Rows, []driver.Value{id})
	}
	return r
}

func entries(total int64, rows ...[]driver.Value) sqltest.Response {
	return sqltest.WithTotal(sqltest.Response{Columns: []string{"id", "name", "kind", "name_only"}, Rows: rows}, total)
}

var (
	directoryEntry = []driver.Value{childID, "audits", "directory", true}
	fileEntry      = []driver.Value{fileID, "salaries.md", "file", false}
)

func expectJSON(t *testing.T, w *httptest.ResponseRecorder, want string) {
	t.Helper()
	expectStatusJSON(t, w, http.StatusOK, want)
}

func expectStatusJSON(t *testing.T, w *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body)
	}
	var got, expected any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %s: %v", w.Body, err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("the body is\n%s\nwant\n%s", w.Body, want)
	}
}

func expectProblem(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status || w.Header().Get("Content-Type") != web.ProblemMediaType {
		t.Errorf("status %d as %q, want a %d problem: %s", w.Code, w.Header().Get("Content-Type"), status, w.Body)
	}
}

func asked(freshness access.Freshness, permission, on string) read {
	return read{freshness, access.Subject{Type: "user", ID: callerID}, permission, on}
}

func expectReads(t *testing.T, e *engine, want ...read) {
	t.Helper()
	if !slices.Equal(e.reads, want) {
		t.Errorf("the authority was asked\n%+v\nwant\n%+v", e.reads, want)
	}
}

var opened = map[string]bool{"open": true}

func TestOpeningADirectoryReturnsItsRecord(t *testing.T) {
	e := &engine{allowed: opened}
	w, _ := serve(t, e, "/api/directories/"+directoryID, directoryRow(true))
	expectJSON(t, w, `{"id":"`+directoryID+`","parent_id":"`+parentID+`","name":"payroll","version":3,"restricted":true}`)
	if got := w.Header().Get("ETag"); got != `"3"` {
		t.Errorf("ETag %s, want \"3\"", got)
	}
	expectReads(t, e, asked(access.Consistent(), "open", "directory:"+directoryID))
}

func TestOpeningAFileReturnsItsRecord(t *testing.T) {
	e := &engine{allowed: opened}
	w, _ := serve(t, e, "/api/files/"+fileID, fileRow())
	expectJSON(t, w, `{"id":"`+fileID+`","parent_id":"`+directoryID+`","name":"salaries.md","version":5,"type":"text/markdown","size":42}`)
	if got := w.Header().Get("ETag"); got != `"5"` {
		t.Errorf("ETag %s, want \"5\"", got)
	}
	expectReads(t, e, asked(access.Consistent(), "open", "file:"+fileID))
}

func TestADirectorysPageChecksOpenThenTakesTheFastestAnswers(t *testing.T) {
	e := &engine{allowed: map[string]bool{"open": true, "manage": true}}
	w, recorder := serve(t, e, "/api/directories/"+directoryID+"/entries?size=2",
		directoryRow(false), restrictedChildren(childID), entries(5, directoryEntry, fileEntry))
	var page struct {
		Items []map[string]any
		Total int
		More  bool
		Next  string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
		t.Fatalf("status %d, %v: %s", w.Code, err, w.Body)
	}
	want := []map[string]any{
		{"id": childID, "name": "audits", "kind": "directory", "name_only": true},
		{"id": fileID, "name": "salaries.md", "kind": "file", "name_only": false},
	}
	if !reflect.DeepEqual(page.Items, want) || page.Total != 5 {
		t.Errorf("items %v and total %d, want %v and 5", page.Items, page.Total, want)
	}
	if recorder.Pending() != 0 {
		t.Errorf("%d statements never ran", recorder.Pending())
	}
	expectReads(t, e,
		asked(access.Consistent(), "open", "directory:"+directoryID),
		asked(access.Freshness{}, "open", "directory:"+childID),
		asked(access.Freshness{}, "manage", "directory:"+childID))
}

func TestTheOtherListsTakeTheFastestAnswers(t *testing.T) {
	granted := []read{
		asked(access.Freshness{}, "granted", "directory"),
		asked(access.Freshness{}, "granted", "file"),
	}
	for target, want := range map[string][]read{
		"/api/shared":          granted,
		"/api/search?q=audits": append(slices.Clone(granted), asked(access.Freshness{}, "owned", "directory")),
	} {
		t.Run(target, func(t *testing.T) {
			e := &engine{}
			w, _ := serve(t, e, target, entries(0))
			expectJSON(t, w, `{"items":[],"page":1,"size":50,"total":0,"more":false}`)
			expectReads(t, e, want...)
		})
	}
}

var itemRoutes = map[string]struct {
	target string
	row    sqltest.Response
	on     string
}{
	"a directory":        {"/api/directories/" + directoryID, directoryRow(false), "directory:" + directoryID},
	"a directory's page": {"/api/directories/" + directoryID + "/entries", directoryRow(false), "directory:" + directoryID},
	"a file":             {"/api/files/" + fileID, fileRow(), "file:" + fileID},
}

func TestARefusalIsForbiddenOnlyToACallerWhoSeesTheItem(t *testing.T) {
	for name, route := range itemRoutes {
		for status, allowed := range map[int]map[string]bool{
			http.StatusNotFound:  {},
			http.StatusForbidden: {"manage": true},
		} {
			t.Run(fmt.Sprintf("%s, %d", name, status), func(t *testing.T) {
				e := &engine{allowed: allowed}
				w, _ := serve(t, e, route.target, route.row)
				expectProblem(t, w, status)
				expectReads(t, e,
					asked(access.Consistent(), "open", route.on),
					asked(access.Consistent(), "manage", route.on))
			})
		}
	}
}

func TestAMissingItemAnswersAsARefusedOneAndAsksNothing(t *testing.T) {
	for name, route := range itemRoutes {
		t.Run(name, func(t *testing.T) {
			e := &engine{allowed: opened}
			missing, _ := serve(t, e, route.target, noRow(route.row))
			expectProblem(t, missing, http.StatusNotFound)
			expectReads(t, e)
			refused, _ := serve(t, &engine{}, route.target, route.row)
			if missing.Body.String() != refused.Body.String() {
				t.Errorf("a missing item answers\n%s\nand a refused one\n%s", missing.Body, refused.Body)
			}
		})
	}
}

func TestARefusedDirectorysPageHidesItBehindABadCursor(t *testing.T) {
	target := itemRoutes["a directory's page"].target + "?cursor=forged"
	w, _ := serve(t, &engine{}, target, directoryRow(false))
	expectProblem(t, w, http.StatusNotFound)
	w, _ = serve(t, &engine{allowed: opened}, target, directoryRow(false))
	expectProblem(t, w, http.StatusBadRequest)
}

func TestAFailedCheckIsUnavailable(t *testing.T) {
	failure := errors.New("SpiceDB is unreachable")
	for name, route := range itemRoutes {
		for _, at := range []string{"open", "manage"} {
			t.Run(name+", "+at, func(t *testing.T) {
				w, _ := serve(t, &engine{err: failure, failAt: at}, route.target, route.row)
				expectProblem(t, w, http.StatusServiceUnavailable)
				if strings.Contains(w.Body.String(), failure.Error()) {
					t.Errorf("the body carries the cause: %s", w.Body)
				}
			})
		}
	}
	for _, target := range []string{"/api/shared", "/api/search"} {
		t.Run(target, func(t *testing.T) {
			w, _ := serve(t, &engine{err: failure}, target)
			expectProblem(t, w, http.StatusServiceUnavailable)
		})
	}
	t.Run("a restricted child of a page", func(t *testing.T) {
		e := &engine{allowed: opened, err: failure, failAt: "manage"}
		w, _ := serve(t, e, itemRoutes["a directory's page"].target, directoryRow(false), restrictedChildren(childID))
		expectProblem(t, w, http.StatusServiceUnavailable)
	})
}

func TestAFailedReadIsNoRefusal(t *testing.T) {
	for name, test := range map[string]struct {
		err  error
		want int
	}{
		"the request's time ran out": {fmt.Errorf("read: %w", context.DeadlineExceeded), http.StatusServiceUnavailable},
		"anything else":              {errors.New("syntax error"), http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := serve(t, &engine{allowed: opened}, "/api/files/"+fileID, sqltest.Response{Err: test.err})
			expectProblem(t, w, test.want)
		})
	}
}

func TestAMalformedRequestAsksNothing(t *testing.T) {
	page := "/api/directories/" + directoryID + "/entries"
	for _, target := range []string{
		"/api/directories/payroll",
		"/api/directories/payroll/entries",
		"/api/files/" + fileID + "0",
		page + "?size=0",
		page + "?size=1001",
		page + "?size=ten",
		page + "?size=%zz",
		page + "?page=2",
		page + "?sort=name",
		page + "?q=audits",
		"/api/directories/payroll/access",
		"/api/directories/" + directoryID + "/access?size=0",
		"/api/directories/" + directoryID + "/access?size=1001",
		"/api/directories/" + directoryID + "/access?page=2",
		"/api/files/" + fileID + "/access?sort=role",
		"/api/files/" + fileID + "/access?role=owner",
		"/api/shared?size=-1",
		"/api/shared?cursor=forged",
		"/api/shared?q=audits",
		"/api/search?cursor=forged",
		"/api/search?size=1001",
		"/api/search?q=a&q=b",
		"/api/search?q[gte]=a",
		"/api/search?q=%00",
		"/api/search?q=%ff",
		"/api/search?name=a",
	} {
		t.Run(target, func(t *testing.T) {
			e := &engine{allowed: opened}
			w, recorder := serve(t, e, target)
			expectProblem(t, w, http.StatusBadRequest)
			expectReads(t, e)
			if calls := recorder.Calls(); len(calls) != 0 {
				t.Errorf("PostgreSQL took %+v, want nothing", calls)
			}
		})
	}
}

func TestACallerPastTheGrantCapIsAConflict(t *testing.T) {
	found := make([]string, lists.DefaultMaxGrants+1)
	for i := range found {
		found[i] = fmt.Sprintf("id-%d", i)
	}
	for _, target := range []string{"/api/shared", "/api/search"} {
		t.Run(target, func(t *testing.T) {
			w, recorder := serve(t, &engine{found: found}, target)
			expectProblem(t, w, http.StatusConflict)
			if calls := recorder.Calls(); len(calls) != 0 {
				t.Errorf("PostgreSQL took %+v, want nothing", calls)
			}
		})
	}
}

func TestVerifyPreparesWhatOpeningAnItemRuns(t *testing.T) {
	service, recorder := newService(t, &engine{}, &store{})
	if err := service.Verify(t.Context()); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	prepared := recorder.SQL(sqltest.OpPrepare)
	if len(prepared) != len(recorder.Calls()) {
		t.Errorf("Verify did %+v, want prepares alone", recorder.Calls())
	}
	for _, name := range []string{"a directory", "a file"} {
		route := itemRoutes[name]
		_, recorder := serve(t, &engine{allowed: opened}, route.target, route.row)
		ran := recorder.SQL(sqltest.OpQuery)
		if len(ran) != 1 || !slices.Contains(prepared, ran[0]) {
			t.Errorf("opening %s ran %q, want one statement of those prepared: %q", name, ran, prepared)
		}
	}
}

func TestVerifyReportsAStatementTheDatabaseRefuses(t *testing.T) {
	service, recorder := newService(t, &engine{}, &store{})
	refusal := errors.New("no such column")
	recorder.FailPrepare = func(string) error { return refusal }
	if err := service.Verify(t.Context()); !errors.Is(err, refusal) || !strings.Contains(err.Error(), "open_directory") || !strings.Contains(err.Error(), "open_file") {
		t.Errorf("Verify: %v, want %v for open_directory and open_file", err, refusal)
	}
}
