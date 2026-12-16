package items_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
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

const (
	destinationID      = "01a2b3c4-0000-4000-8000-0000000000d3"
	destinationVersion = int64(7)
)

type relocatable struct {
	target, on string
	row        sqltest.Response
	id, name   string
	version    int64
}

var relocatables = map[string]relocatable{
	"a directory": {"/api/directories/" + directoryID, "directory:" + directoryID, directoryRow(false), directoryID, "payroll", directoryVersion},
	"a file":      {"/api/files/" + fileID, "file:" + fileID, fileRow(), fileID, "salaries.md", fileVersion},
}

func destinationRow() sqltest.Response {
	return sqltest.Response{
		Columns: directoryRow(false).Columns,
		Rows:    [][]driver.Value{{destinationID, blobfs.RootID, "archive", destinationVersion, false}},
	}
}

const (
	renameBody = `{"name":"renamed"}`
	moveBody   = `{"parent_id":"` + destinationID + `"}`
)

func postAt(t *testing.T, ifMatch, target, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(body))
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	return r
}

func tag(version int64) string { return fmt.Sprintf(`"%d"`, version) }

func (r relocatable) rename(t *testing.T, e *engine, st *store, version int64) *httptest.ResponseRecorder {
	t.Helper()
	w, _ := sendRequest(t, e, st, postAt(t, tag(version), r.target+"/rename", renameBody), r.row)
	return w
}

func (r relocatable) move(t *testing.T, e *engine, st *store, version int64) *httptest.ResponseRecorder {
	t.Helper()
	w, _ := sendRequest(t, e, st, postAt(t, tag(version), r.target+"/move", moveBody), r.row, destinationRow())
	return w
}

func expectNewVersion(t *testing.T, w *httptest.ResponseRecorder, version int64) {
	t.Helper()
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 || w.Header().Get("ETag") != tag(version) {
		t.Errorf("status %d, ETag %s, and %q, want 204, %s, and nothing", w.Code, w.Header().Get("ETag"), w.Body, tag(version))
	}
}

func destinationHeld() string { return fmt.Sprintf("hold at %d %s", destinationVersion, destinationID) }

func TestARenameChecksRenameAloneAndRecordsNoEvent(t *testing.T) {
	for name, r := range relocatables {
		t.Run(name, func(t *testing.T) {
			e, st := &engine{allowed: map[string]bool{"rename": true}}, &store{}
			expectNewVersion(t, r.rename(t, e, st, r.version), r.version+1)
			expectReads(t, e, asked(access.Consistent(), "rename", r.on))
			parent := map[string]string{directoryID: parentID, fileID: directoryID}[r.id]
			done := []string{fmt.Sprintf("place %s at %d as renamed in %s", r.id, r.version, parent)}
			if r.id == fileID {
				done = append([]string{"hold " + parent}, done...)
			}
			st.expect(t, done...)
		})
	}
}

func TestAMoveChecksMoveOnTheItemAndCreateOnTheDestination(t *testing.T) {
	for name, r := range relocatables {
		t.Run(name, func(t *testing.T) {
			e, st := &engine{allowed: map[string]bool{"move": true, "create": true}}, &store{}
			expectNewVersion(t, r.move(t, e, st, r.version), r.version+1)
			expectReads(t, e,
				asked(access.Consistent(), "move", r.on),
				asked(access.Consistent(), "create", "directory:"+destinationID))
			st.expect(t, destinationHeld(),
				fmt.Sprintf("place %s at %d as %s in %s", r.id, r.version, r.name, destinationID),
				"record "+r.id, "apply "+r.id)
		})
	}
}

func TestARefusalToRenameOrMoveComesBeforeItsVersion(t *testing.T) {
	for name, r := range relocatables {
		for operation, send := range map[string]func(*testing.T, *engine, *store, int64) *httptest.ResponseRecorder{"rename": r.rename, "move": r.move} {
			own, opens, manages := asked(access.Consistent(), operation, r.on), asked(access.Consistent(), "open", r.on), asked(access.Consistent(), "manage", r.on)
			for _, c := range []struct {
				name    string
				allowed map[string]bool
				status  int
				reads   []read
			}{
				{"a caller who may open it", opened, http.StatusForbidden, []read{own, opens}},
				{"a caller who may manage it", map[string]bool{"manage": true}, http.StatusForbidden, []read{own, opens, manages}},
				{"a caller who sees nothing", map[string]bool{"create": true}, http.StatusNotFound, []read{own, opens, manages}},
			} {
				t.Run(operation+" "+name+", "+c.name, func(t *testing.T) {
					for _, version := range []int64{r.version, r.version - 1} {
						e, st := &engine{allowed: c.allowed}, &store{}
						expectProblem(t, send(t, e, st, version), c.status)
						expectReads(t, e, c.reads...)
						st.expect(t)
					}
				})
			}
			t.Run(operation+" "+name+" that is missing", func(t *testing.T) {
				e, st := &engine{allowed: map[string]bool{operation: true}}, &store{}
				body := map[string]string{"rename": renameBody, "move": moveBody}[operation]
				w, _ := sendRequest(t, e, st, postAt(t, tag(r.version), r.target+"/"+operation, body), noRow(r.row))
				expectProblem(t, w, http.StatusNotFound)
				expectReads(t, e)
				st.expect(t)
			})
			t.Run(operation+" "+name+" at another version", func(t *testing.T) {
				for _, version := range []int64{r.version - 1, r.version + 1, 0, -1} {
					st := &store{}
					w := send(t, &engine{allowed: map[string]bool{operation: true, "create": true}}, st, version)
					expectProblem(t, w, http.StatusPreconditionFailed)
					st.expect(t)
				}
			})
		}
	}
}

func TestAMoveRefusedByItsDestinationMovesNothing(t *testing.T) {
	into := "directory:" + destinationID
	for name, r := range relocatables {
		moves, creates := asked(access.Consistent(), "move", r.on), asked(access.Consistent(), "create", into)
		opens, manages := asked(access.Consistent(), "open", into), asked(access.Consistent(), "manage", into)
		for _, c := range []struct {
			name    string
			allowed map[string]bool
			row     sqltest.Response
			status  int
			reads   []read
		}{
			{"may open", map[string]bool{"move": true, "open": true}, destinationRow(), http.StatusForbidden, []read{moves, creates, opens}},
			{"may manage", map[string]bool{"move": true, "manage": true}, destinationRow(), http.StatusForbidden, []read{moves, creates, opens, manages}},
			{"may not see", map[string]bool{"move": true}, destinationRow(), http.StatusNotFound, []read{moves, creates, opens, manages}},
			{"names in vain", map[string]bool{"move": true, "create": true}, noRow(destinationRow()), http.StatusNotFound, []read{moves}},
		} {
			t.Run(name+" into a directory the caller "+c.name, func(t *testing.T) {
				e, st := &engine{allowed: c.allowed}, &store{}
				w, _ := sendRequest(t, e, st, postAt(t, tag(r.version), r.target+"/move", moveBody), r.row, c.row)
				expectProblem(t, w, c.status)
				expectReads(t, e, c.reads...)
				st.expect(t)
			})
		}
	}
}

func TestARenameOrMoveThatCannotBeCheckedChangesNothing(t *testing.T) {
	for name, r := range relocatables {
		for _, c := range []struct {
			operation, at string
			allowed       map[string]bool
		}{
			{"rename", "rename", nil},
			{"rename", "open", nil},
			{"rename", "manage", nil},
			{"move", "move", nil},
			{"move", "open", nil},
			{"move", "manage", nil},
			{"move", "create", map[string]bool{"move": true}},
			{"move", "manage", map[string]bool{"move": true}},
		} {
			t.Run(fmt.Sprintf("%s %s with no answer for %s, allowed %v", c.operation, name, c.at, slices.Collect(maps.Keys(c.allowed))), func(t *testing.T) {
				st := &store{}
				e := &engine{allowed: c.allowed, err: errors.New("SpiceDB is unreachable"), failAt: c.at}
				send := map[string]func(*testing.T, *engine, *store, int64) *httptest.ResponseRecorder{"rename": r.rename, "move": r.move}[c.operation]
				w := send(t, e, st, r.version)
				expectProblem(t, w, http.StatusServiceUnavailable)
				if strings.Contains(w.Body.String(), items.NotAppliedType) {
					t.Errorf("nothing was recorded, and the body says it was: %s", w.Body)
				}
				st.expect(t)
			})
		}
	}
}

func TestAMalformedRenameOrMoveAsksNothing(t *testing.T) {
	for name, r := range relocatables {
		collection := r.target[:strings.LastIndex(r.target, "/")]
		for _, c := range []struct {
			name, ifMatch, target, body string
			status                      int
			detail                      string
		}{
			{"a rename with no version", "", r.target + "/rename", renameBody, http.StatusPreconditionRequired, "requires an If-Match"},
			{"a move with no version", "", r.target + "/move", moveBody, http.StatusPreconditionRequired, "requires an If-Match"},
			{"a rename with a weak version", `W/"3"`, r.target + "/rename", renameBody, http.StatusBadRequest, "If-Match"},
			{"a move with any version", `*`, r.target + "/move", moveBody, http.StatusBadRequest, "If-Match"},
			{"a rename of a malformed id", `"3"`, collection + "/payroll/rename", renameBody, http.StatusBadRequest, "must be a UUID"},
			{"a move of a malformed id", `"3"`, collection + "/payroll/move", moveBody, http.StatusBadRequest, "must be a UUID"},
			{"a rename with no body", `"3"`, r.target + "/rename", ``, http.StatusBadRequest, "empty body"},
			{"a rename with no name", `"3"`, r.target + "/rename", `{}`, http.StatusBadRequest, "the name must not be empty"},
			{"a rename with a slash", `"3"`, r.target + "/rename", `{"name":"a/b"}`, http.StatusBadRequest, "the name must not contain /"},
			{"a rename that moves", `"3"`, r.target + "/rename", `{"name":"a","parent_id":"` + destinationID + `"}`, http.StatusBadRequest, "parent_id"},
			{"a move that renames", `"3"`, r.target + "/move", `{"name":"a","parent_id":"` + destinationID + `"}`, http.StatusBadRequest, "name"},
			{"a move with no destination", `"3"`, r.target + "/move", `{}`, http.StatusBadRequest, "the parent_id must be a UUID"},
			{"a move to a malformed id", `"3"`, r.target + "/move", `{"parent_id":"archive"}`, http.StatusBadRequest, "the parent_id must be a UUID"},
			{"a body too large", `"3"`, r.target + "/rename", `{"name":"` + strings.Repeat("n", 16<<10) + `"}`, http.StatusRequestEntityTooLarge, "limit"},
		} {
			t.Run(name+", "+c.name, func(t *testing.T) {
				e, st := &engine{allowed: map[string]bool{"rename": true, "move": true, "create": true}}, &store{}
				w, recorder := sendRequest(t, e, st, postAt(t, c.ifMatch, c.target, c.body))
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
}

func TestARenameOrMoveThatStopsPartwaySaysWhatWasRecorded(t *testing.T) {
	all := map[string]bool{"rename": true, "move": true, "create": true}
	for name, r := range relocatables {
		for _, c := range []struct {
			name   string
			store  store
			status int
			detail string
		}{
			{"changed since its check", store{moveErr: fmt.Errorf("move: %w", tree.ErrVersionMismatch)}, http.StatusPreconditionFailed, "version If-Match names"},
			{"deleted since its check", store{moveErr: fmt.Errorf("move: %w", blobfs.ErrNotFound)}, http.StatusNotFound, ""},
			{"under a taken name", store{moveErr: fmt.Errorf("move: %w", blobfs.ErrNameTaken)}, http.StatusConflict, "the name is taken"},
			{"under the name of an item being deleted", store{moveErr: &blobfs.DeletingError{ID: childID}}, http.StatusConflict, "the name is taken"},
			{"out of time before its commit", store{moveErr: fmt.Errorf("move: %w", context.DeadlineExceeded)}, http.StatusServiceUnavailable, ""},
			{"whose commit failed", store{commitErr: sqlate.ErrConnectionFailed}, http.StatusInternalServerError, "may be recorded"},
		} {
			for operation, send := range map[string]func(*testing.T, *engine, *store, int64) *httptest.ResponseRecorder{"rename": r.rename, "move": r.move} {
				t.Run(operation+" "+name+" "+c.name, func(t *testing.T) {
					stopped := c.store
					w := send(t, &engine{allowed: all}, &stopped, r.version)
					expectProblem(t, w, c.status)
					if !strings.Contains(w.Body.String(), c.detail) || strings.Contains(w.Body.String(), items.NotAppliedType) || w.Header().Get("ETag") != "" {
						t.Errorf("the body lacks %q, or says the change was recorded: %s", c.detail, w.Body)
					}
				})
			}
		}
		t.Run("move "+name+" into a directory that changed since its check", func(t *testing.T) {
			w := r.move(t, &engine{allowed: all}, &store{holdErr: fmt.Errorf("hold: %w", tree.ErrStale)}, r.version)
			expectProblem(t, w, http.StatusConflict)
			if !strings.Contains(w.Body.String(), "changed while") {
				t.Errorf("the body doesn't say a directory changed: %s", w.Body)
			}
		})
		t.Run("move "+name+" to where it is", func(t *testing.T) {
			parent := map[string]string{directoryID: parentID, fileID: directoryID}[r.id]
			there := destinationRow()
			there.Rows = [][]driver.Value{{parent, nil, "above", destinationVersion, false}}
			st := &store{}
			body := `{"parent_id":"` + strings.ToUpper(parent) + `"}`
			w, _ := sendRequest(t, &engine{allowed: all}, st, postAt(t, tag(r.version), r.target+"/move", body), r.row, there)
			expectProblem(t, w, http.StatusBadRequest)
			if !strings.Contains(w.Body.String(), "already in that directory") {
				t.Errorf("the body doesn't say the item is there: %s", w.Body)
			}
			st.expect(t)
		})
		t.Run("move "+name+" recorded and not applied", func(t *testing.T) {
			w := r.move(t, &engine{allowed: all}, &store{applyErr: context.DeadlineExceeded}, r.version)
			expectProblem(t, w, http.StatusServiceUnavailable)
			var p web.Problem
			if err := p.UnmarshalJSON(w.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if p.Type != items.NotAppliedType || p.Extras["id"] != r.id {
				t.Errorf("the problem is %+v, want %s about %s", p, items.NotAppliedType, r.id)
			}
		})
	}
}

func TestADirectoryIsRefusedWhereTheTreeCannotTakeIt(t *testing.T) {
	all := map[string]bool{"rename": true, "move": true, "create": true}
	r := relocatables["a directory"]
	for _, c := range []struct {
		name      string
		operation func(*testing.T, *engine, *store, int64) *httptest.ResponseRecorder
		store     store
		status    int
		detail    string
	}{
		{"the root renamed", r.rename, store{root: true}, http.StatusBadRequest, "the root directory can't be renamed, moved"},
		{"the root moved", r.move, store{root: true}, http.StatusBadRequest, "the root directory can't be renamed, moved"},
		{"beneath itself", r.move, store{moveErr: fmt.Errorf("move: %w", blobfs.ErrCycle)}, http.StatusConflict, "into itself"},
		{"with a subtree past the limit", r.move, store{level: 30, height: 3}, http.StatusConflict, "below the level limit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := c.operation(t, &engine{allowed: all}, &c.store, r.version)
			expectProblem(t, w, c.status)
			if !strings.Contains(w.Body.String(), c.detail) || slices.Contains(c.store.done, "record "+directoryID) {
				t.Errorf("the body lacks %q, or an event was recorded after %q: %s", c.detail, c.store.done, w.Body)
			}
		})
	}
}
