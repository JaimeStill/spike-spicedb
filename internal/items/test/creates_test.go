package items_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

var creates = map[string]struct {
	target, body string
	step         string
	id, location string
	etag, record string
}{
	"a directory": {
		target:   "/api/directories/" + directoryID + "/directories",
		body:     `{"name":"audits"}`,
		step:     "create audits in " + directoryID,
		id:       childID,
		location: "/api/directories/" + childID,
		etag:     `"1"`,
		record:   `{"id":"` + childID + `","parent_id":"` + directoryID + `","name":"audits","version":1,"restricted":false}`,
	},
	"a file": {
		target:   "/api/directories/" + directoryID + "/files",
		body:     `{"name":"plan.md","type":"text/markdown"}`,
		step:     "create plan.md as text/markdown in " + directoryID,
		id:       fileID,
		location: "/api/files/" + fileID,
		etag:     `"2"`,
		record:   `{"id":"` + fileID + `","parent_id":"` + directoryID + `","name":"plan.md","version":2,"type":"text/markdown","size":0}`,
	},
}

var creator = map[string]bool{"create": true}

func create(t *testing.T, e *engine, st *store, target, body string, responses ...sqltest.Response) (*httptest.ResponseRecorder, *sqltest.Recorder) {
	t.Helper()
	return sendRequest(t, e, st, httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(body)), responses...)
}

func TestACreateChecksCreateOnTheParentThenRunsAtTheVersionRead(t *testing.T) {
	for name, c := range creates {
		t.Run(name, func(t *testing.T) {
			e, st := &engine{allowed: creator}, &store{}
			w, _ := create(t, e, st, c.target, c.body, directoryRow(false))
			expectStatusJSON(t, w, http.StatusCreated, c.record)
			if location, etag := w.Header().Get("Location"), w.Header().Get("ETag"); location != c.location || etag != c.etag {
				t.Errorf("Location %s and ETag %s, want %s and %s", location, etag, c.location, c.etag)
			}
			expectReads(t, e, asked(access.Consistent(), "create", "directory:"+directoryID))
			st.expect(t, held(), c.step, "record "+c.id, "apply "+c.id)
		})
	}
}

func TestARefusedCreateCreatesNothing(t *testing.T) {
	on := "directory:" + directoryID
	own, opens, manages := asked(access.Consistent(), "create", on), asked(access.Consistent(), "open", on), asked(access.Consistent(), "manage", on)
	for name, c := range creates {
		for _, r := range []struct {
			name    string
			allowed map[string]bool
			status  int
			reads   []read
		}{
			{"a caller who may open the parent", opened, http.StatusForbidden, []read{own, opens}},
			{"a caller who may manage the parent", map[string]bool{"manage": true}, http.StatusForbidden, []read{own, opens, manages}},
			{"a caller who sees nothing", nil, http.StatusNotFound, []read{own, opens, manages}},
		} {
			t.Run(name+", "+r.name, func(t *testing.T) {
				e, st := &engine{allowed: r.allowed}, &store{}
				w, _ := create(t, e, st, c.target, c.body, directoryRow(false))
				expectProblem(t, w, r.status)
				expectReads(t, e, r.reads...)
				st.expect(t)
			})
		}
		t.Run(name+", in a missing parent", func(t *testing.T) {
			e, st := &engine{allowed: creator}, &store{}
			w, _ := create(t, e, st, c.target, c.body, noRow(directoryRow(false)))
			expectProblem(t, w, http.StatusNotFound)
			expectReads(t, e)
			st.expect(t)
		})
		for _, at := range []string{"create", "open", "manage"} {
			t.Run(name+", with no answer for "+at, func(t *testing.T) {
				st := &store{}
				w, _ := create(t, &engine{err: errors.New("SpiceDB is unreachable"), failAt: at}, st, c.target, c.body, directoryRow(false))
				expectProblem(t, w, http.StatusServiceUnavailable)
				if strings.Contains(w.Body.String(), items.NotAppliedType) {
					t.Errorf("nothing was recorded, and the body says it was: %s", w.Body)
				}
				st.expect(t)
			})
		}
	}
}

func TestAMalformedCreateAsksNothing(t *testing.T) {
	directories, files := creates["a directory"].target, creates["a file"].target
	long := strings.Repeat("n", blobfs.MaxNameLength+1)
	for _, c := range []struct {
		name, target, body string
		status             int
		detail             string
	}{
		{"a malformed parent", "/api/directories/payroll/directories", `{"name":"audits"}`, http.StatusBadRequest, "must be a UUID"},
		{"a file's malformed parent", "/api/directories/payroll/files", creates["a file"].body, http.StatusBadRequest, "must be a UUID"},
		{"no body", directories, ``, http.StatusBadRequest, "empty body"},
		{"a body that isn't JSON", directories, `audits`, http.StatusBadRequest, "body: "},
		{"two values", directories, `{"name":"a"}{"name":"b"}`, http.StatusBadRequest, "unexpected data"},
		{"a member it doesn't take", directories, `{"name":"audits","restricted":true}`, http.StatusBadRequest, "restricted"},
		{"a directory's type", directories, `{"name":"audits","type":"text/plain"}`, http.StatusBadRequest, "type"},
		{"a body too large", directories, `{"name":"` + strings.Repeat("n", 16<<10) + `"}`, http.StatusRequestEntityTooLarge, "limit"},
		{"no name", directories, `{}`, http.StatusBadRequest, "the name must not be empty"},
		{"a file with no name", files, `{"type":"text/plain"}`, http.StatusBadRequest, "the name must not be empty"},
		{"a name with a slash", directories, `{"name":"a/b"}`, http.StatusBadRequest, "the name must not contain /"},
		{"the name ..", directories, `{"name":".."}`, http.StatusBadRequest, "the name must not be . or .."},
		{"a name with a NUL", directories, `{"name":"a\u0000"}`, http.StatusBadRequest, "the name must not contain control characters"},
		{"a name too long", directories, `{"name":"` + long + `"}`, http.StatusBadRequest, "the name must be at most 255 characters"},
		{"a file with no type", files, `{"name":"plan.md"}`, http.StatusBadRequest, "the type must not be empty"},
		{"a type that isn't one", files, `{"name":"plan.md","type":"markdown"}`, http.StatusBadRequest, "the type must be a media type"},
		{"a type with a NUL", files, `{"name":"plan.md","type":"text/plain; a=\"\u0000\""}`, http.StatusBadRequest, "the type must be a media type"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, st := &engine{allowed: creator}, &store{}
			w, recorder := create(t, e, st, c.target, c.body)
			expectProblem(t, w, c.status)
			if !strings.Contains(w.Body.String(), c.detail) || strings.Contains(w.Body.String(), "items:") {
				t.Errorf("the body lacks %q, or names the package: %s", c.detail, w.Body)
			}
			expectReads(t, e)
			st.expect(t)
			if calls := recorder.Calls(); len(calls) != 0 {
				t.Errorf("PostgreSQL took %+v, want nothing", calls)
			}
		})
	}
}

func TestACreateThatStopsPartwaySaysWhatWasRecorded(t *testing.T) {
	for name, c := range creates {
		for _, stop := range []struct {
			name   string
			store  store
			status int
			detail string
		}{
			{"in a parent that changed since its check", store{holdErr: fmt.Errorf("hold: %w", tree.ErrStale)}, http.StatusConflict, "changed while"},
			{"in a parent deleted since its check", store{holdErr: fmt.Errorf("hold: %w", blobfs.ErrNotFound)}, http.StatusNotFound, ""},
			{"under a taken name", store{createErr: fmt.Errorf("create: %w", blobfs.ErrNameTaken)}, http.StatusConflict, "the name is taken"},
			{"under the name of an item being deleted", store{createErr: &blobfs.DeletingError{ID: childID}}, http.StatusConflict, "the name is taken"},
			{"out of time before its commit", store{createErr: fmt.Errorf("create: %w", context.DeadlineExceeded)}, http.StatusServiceUnavailable, ""},
		} {
			t.Run(name+" "+stop.name, func(t *testing.T) {
				w, _ := create(t, &engine{allowed: creator}, &stop.store, c.target, c.body, directoryRow(false))
				expectProblem(t, w, stop.status)
				if !strings.Contains(w.Body.String(), stop.detail) || strings.Contains(w.Body.String(), items.NotAppliedType) {
					t.Errorf("the body lacks %q, or says the create was recorded: %s", stop.detail, w.Body)
				}
				stop.store.expect(t, held())
			})
		}
		t.Run(name+" recorded and not applied", func(t *testing.T) {
			w, _ := create(t, &engine{allowed: creator}, &store{applyErr: context.DeadlineExceeded}, c.target, c.body, directoryRow(false))
			expectProblem(t, w, http.StatusServiceUnavailable)
			var p web.Problem
			if err := p.UnmarshalJSON(w.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if p.Type != items.NotAppliedType || p.Extras["id"] != c.id || w.Header().Get("Location") != "" {
				t.Errorf("the problem is %+v at %q, want %s about %s at no Location", p, w.Header().Get("Location"), items.NotAppliedType, c.id)
			}
		})
		t.Run(name+" whose commit failed", func(t *testing.T) {
			w, _ := create(t, &engine{allowed: creator}, &store{commitErr: sqlate.ErrConnectionFailed}, c.target, c.body, directoryRow(false))
			expectProblem(t, w, http.StatusInternalServerError)
			if !strings.Contains(w.Body.String(), "may be recorded") {
				t.Errorf("the body doesn't say the change may be recorded: %s", w.Body)
			}
		})
	}
}

func TestOnlyADirectoryIsRefusedBelowTheLevelLimit(t *testing.T) {
	for name, want := range map[string]int{"a directory": http.StatusConflict, "a file": http.StatusCreated} {
		t.Run(name, func(t *testing.T) {
			w, _ := create(t, &engine{allowed: creator}, &store{level: 32}, creates[name].target, creates[name].body, directoryRow(false))
			if w.Code != want || want == http.StatusConflict && !strings.Contains(w.Body.String(), "below the level limit") {
				t.Errorf("status %d, want %d: %s", w.Code, want, w.Body)
			}
		})
	}
}
