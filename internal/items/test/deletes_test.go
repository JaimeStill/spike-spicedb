package items_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const fileTarget = "/api/files/" + fileID

var deletes = map[string]bool{"delete": true}

func deletion(t *testing.T, ifMatch, target string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, target, nil)
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	return r
}

func expectDeleted(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 || w.Header().Get("ETag") != "" {
		t.Errorf("status %d, ETag %q, and %q, want 204 and nothing", w.Code, w.Header().Get("ETag"), w.Body)
	}
}

func TestADeleteChecksDeleteAloneThenClearsTheFile(t *testing.T) {
	var log bytes.Buffer
	e, st := &engine{allowed: deletes}, &store{}
	w, _ := sendLogging(t, &log, e, st, deletion(t, tag(fileVersion), fileTarget), fileRow())
	expectDeleted(t, w)
	expectReads(t, e, asked(access.Consistent(), "delete", "file:"+fileID))
	st.expect(t, "delete at 5 "+fileID, "clear file "+fileID, "purge "+fileID)
	if strings.Contains(log.String(), "cleanup") {
		t.Errorf("a finished delete logged a cleanup: %s", log.String())
	}
}

func TestARefusalToDeleteChangesNothingAndComesBeforeTheVersion(t *testing.T) {
	on := "file:" + fileID
	own, opens, manages := asked(access.Consistent(), "delete", on), asked(access.Consistent(), "open", on), asked(access.Consistent(), "manage", on)
	for _, c := range []struct {
		name    string
		allowed map[string]bool
		status  int
		reads   []read
	}{
		{"a caller who may open it", opened, http.StatusForbidden, []read{own, opens}},
		{"a caller who may manage it", map[string]bool{"manage": true}, http.StatusForbidden, []read{own, opens, manages}},
		{"a caller who may edit it and not see it", map[string]bool{"rename": true, "move": true}, http.StatusNotFound, []read{own, opens, manages}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, version := range []int64{fileVersion, fileVersion - 1} {
				e, st := &engine{allowed: c.allowed}, &store{}
				w, _ := sendRequest(t, e, st, deletion(t, tag(version), fileTarget), fileRow())
				expectProblem(t, w, c.status)
				expectReads(t, e, c.reads...)
				st.expect(t)
			}
		})
	}
	t.Run("a missing file", func(t *testing.T) {
		e, st := &engine{allowed: deletes}, &store{}
		w, _ := sendRequest(t, e, st, deletion(t, tag(fileVersion), fileTarget), noRow(fileRow()))
		expectProblem(t, w, http.StatusNotFound)
		expectReads(t, e)
		st.expect(t)
	})
	for _, at := range []string{"delete", "open", "manage"} {
		t.Run("no answer for "+at, func(t *testing.T) {
			st := &store{}
			w, _ := sendRequest(t, &engine{err: errors.New("SpiceDB is unreachable"), failAt: at}, st, deletion(t, tag(fileVersion), fileTarget), fileRow())
			expectProblem(t, w, http.StatusServiceUnavailable)
			st.expect(t)
		})
	}
}

func TestAMalformedDeleteAsksNothing(t *testing.T) {
	for _, c := range []struct {
		name, ifMatch, target string
		status                int
		detail                string
	}{
		{"no version", "", fileTarget, http.StatusPreconditionRequired, "requires an If-Match"},
		{"a weak version", `W/"5"`, fileTarget, http.StatusBadRequest, "If-Match"},
		{"any version", `*`, fileTarget, http.StatusBadRequest, "If-Match"},
		{"a malformed id", `"5"`, "/api/files/salaries", http.StatusBadRequest, "must be a UUID"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, st := &engine{allowed: deletes}, &store{}
			w, recorder := sendRequest(t, e, st, deletion(t, c.ifMatch, c.target))
			expectProblem(t, w, c.status)
			if !strings.Contains(w.Body.String(), c.detail) {
				t.Errorf("the body lacks %q: %s", c.detail, w.Body)
			}
			expectReads(t, e)
			st.expect(t)
			if calls := recorder.Calls(); len(calls) != 0 {
				t.Errorf("PostgreSQL took %+v, want nothing", calls)
			}
		})
	}
}

func TestADeleteThatDoesNotCommitClearsNothing(t *testing.T) {
	for _, c := range []struct {
		name   string
		store  store
		status int
		detail string
		done   []string
	}{
		{"changed since its check", store{deleteErr: fmt.Errorf("delete: %w", tree.ErrVersionMismatch)}, http.StatusPreconditionFailed, "version If-Match names", nil},
		{"deleted since its check", store{deleteErr: fmt.Errorf("delete: %w", blobfs.ErrNotFound)}, http.StatusNotFound, "", nil},
		{"out of time", store{deleteErr: fmt.Errorf("delete: %w", context.DeadlineExceeded)}, http.StatusServiceUnavailable, "", nil},
		{"whose commit failed", store{commitErr: sqlate.ErrConnectionFailed}, http.StatusInternalServerError, "may be recorded", []string{"delete at 5 " + fileID}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, _ := sendRequest(t, &engine{allowed: deletes}, &c.store, deletion(t, tag(fileVersion), fileTarget), fileRow())
			expectProblem(t, w, c.status)
			if !strings.Contains(w.Body.String(), c.detail) || strings.Contains(w.Body.String(), items.NotAppliedType) {
				t.Errorf("the body lacks %q, or names a change to apply: %s", c.detail, w.Body)
			}
			c.store.expect(t, c.done...)
		})
	}
}

func TestADeleteWhoseCleanupFailsIsStillDoneAndLogged(t *testing.T) {
	cause := errors.New("the cleanup broke")
	for name, st := range map[string]*store{"the clearing": {clearErr: cause}, "the row": {purgeErr: cause}} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			w, _ := sendLogging(t, &log, &engine{allowed: deletes}, st, deletion(t, tag(fileVersion), fileTarget), fileRow())
			expectDeleted(t, w)
			for _, part := range []string{"level=WARN", "the sweeper will finish its cleanup", "id=" + fileID, cause.Error()} {
				if !strings.Contains(log.String(), part) {
					t.Errorf("the log lacks %q: %s", part, log.String())
				}
			}
		})
	}
}
