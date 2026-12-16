package items_test

import (
	"database/sql/driver"
	"errors"
	"fmt"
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
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

var sharer = map[string]bool{"share": true}

func holderBody(kind, id string) string {
	return fmt.Sprintf(`"holder":{"kind":%q,"id":%q}`, kind, id)
}

var grantChanges = map[string]struct {
	operation, body, entry string
	held                   []string
}{
	"a grant to a user":     {"grant", `{` + holderBody("user", "paula") + `,"role":"editor"}`, `user:paula# "editor"`, nil},
	"a revoke from a user":  {"revoke", `{` + holderBody("user", "paula") + `}`, `user:paula# ""`, nil},
	"a revoke from a group": {"revoke", `{` + holderBody("group", "staff") + `}`, `group:staff#member ""`, nil},
	"a grant to a group":    {"grant", `{` + holderBody("group", groupID) + `,"role":"editor"}`, `group:` + groupID + `#member "editor"`, []string{"hold group " + groupID}},
}

func (r relocatable) share(t *testing.T, e *engine, st *store, operation, body string, row sqltest.Response) *httptest.ResponseRecorder {
	t.Helper()
	w, _ := sendRequest(t, e, st, postAt(t, "", r.target+"/"+operation, body), row)
	return w
}

func TestAChangeToAGrantChecksShareAloneThenRunsAtTheVersionRead(t *testing.T) {
	for on, r := range relocatables {
		for name, c := range grantChanges {
			t.Run(name+" on "+on, func(t *testing.T) {
				e, st := &engine{allowed: sharer}, &store{}
				w := r.share(t, e, st, c.operation, c.body, r.row)
				if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
					t.Errorf("status %d with %q, want 204 with nothing", w.Code, w.Body)
				}
				expectReads(t, e, asked(access.Consistent(), "share", r.on))
				st.expect(t, slices.Concat([]string{fmt.Sprintf("hold at %d %s", r.version, r.id)}, c.held,
					[]string{"log that " + callerID + " made " + c.entry + " on " + r.id, "record " + r.id, "apply " + r.id})...)
			})
		}
	}
}

func TestARefusedChangeToAGrantRecordsNothing(t *testing.T) {
	for on, r := range relocatables {
		own, opens, manages := asked(access.Consistent(), "share", r.on), asked(access.Consistent(), "open", r.on), asked(access.Consistent(), "manage", r.on)
		for name, c := range grantChanges {
			for _, refusal := range []struct {
				name   string
				engine engine
				row    sqltest.Response
				status int
				reads  []read
			}{
				{"a caller who may open it", engine{allowed: opened}, r.row, http.StatusForbidden, []read{own, opens}},
				{"a caller who sees nothing", engine{}, r.row, http.StatusNotFound, []read{own, opens, manages}},
				{"a missing item", engine{allowed: sharer}, noRow(r.row), http.StatusNotFound, nil},
				{"no answer", engine{err: errors.New("down"), failAt: "share"}, r.row, http.StatusServiceUnavailable, []read{own}},
			} {
				t.Run(name+" on "+on+", "+refusal.name, func(t *testing.T) {
					e, st := refusal.engine, &store{}
					w := r.share(t, &e, st, c.operation, c.body, refusal.row)
					expectProblem(t, w, refusal.status)
					if strings.Contains(w.Body.String(), items.NotAppliedType) {
						t.Errorf("nothing was recorded, and the body says it was: %s", w.Body)
					}
					expectReads(t, &e, refusal.reads...)
					st.expect(t)
				})
			}
		}
	}
}

func TestAMalformedChangeToAGrantAsksNothing(t *testing.T) {
	const role = `,"role":"viewer"`
	user := holderBody("user", "paula")
	for name, c := range map[string]struct{ operation, body, reason string }{
		"no body":                    {"grant", ``, ""},
		"no holder":                  {"grant", `{"role":"viewer"}`, "holder.kind"},
		"no role":                    {"grant", `{` + user + `}`, "the role"},
		"a role that isn't one":      {"grant", `{` + user + `,"role":"parent"}`, "the role"},
		"another kind of holder":     {"grant", `{` + holderBody("directory", directoryID) + role + `}`, "holder.kind"},
		"a group by its name":        {"grant", `{` + holderBody("group", "staff") + role + `}`, "holder.id"},
		"a group's id in upper case": {"grant", `{` + holderBody("group", strings.ToUpper(groupID)) + role + `}`, "holder.id"},
		"every user":                 {"grant", `{` + holderBody("user", "*") + role + `}`, "holder.id"},
		"no id":                      {"grant", `{` + holderBody("user", "") + role + `}`, "holder.id"},
		"an id with a space":         {"grant", `{` + holderBody("user", "pau la") + role + `}`, "holder.id"},
		"an id with a line break":    {"grant", `{` + holderBody("user", "paula\n") + role + `}`, "holder.id"},
		"an id past the length":      {"grant", `{` + holderBody("user", strings.Repeat("p", 1025)) + role + `}`, "holder.id"},
		"another member":             {"grant", `{` + user + role + `,"until":"tomorrow"}`, ""},
		"a revoke of a role":         {"revoke", `{` + user + role + `}`, ""},
		"a revoke from every user":   {"revoke", `{` + holderBody("user", "*") + `}`, "holder.id"},
		"a revoke with no holder":    {"revoke", `{}`, "holder.kind"},
	} {
		t.Run(name, func(t *testing.T) {
			e, st := &engine{allowed: sharer}, &store{}
			w := relocatables["a directory"].share(t, e, st, c.operation, c.body, directoryRow(false))
			expectProblem(t, w, http.StatusBadRequest)
			if !strings.Contains(w.Body.String(), c.reason) {
				t.Errorf("the problem doesn't name %q: %s", c.reason, w.Body)
			}
			expectReads(t, e)
			st.expect(t)
		})
	}
}

func TestAChangeToAGrantThatStopsPartwaySaysWhatWasRecorded(t *testing.T) {
	root := relocatable{target: "/api/directories/" + blobfs.RootID, row: sqltest.Response{
		Columns: directoryRow(false).Columns,
		Rows:    [][]driver.Value{{blobfs.RootID, nil, "/", int64(1), false}},
	}}
	for name, c := range map[string]struct {
		on       relocatable
		store    store
		status   int
		recorded bool
	}{
		"an item that changed since its check": {relocatables["a file"], store{holdErr: fmt.Errorf("hold: %w", tree.ErrStale)}, http.StatusConflict, false},
		"the root's last owner":                {root, store{ownerErr: sharing.ErrLastOwner}, http.StatusConflict, false},
		"the root's owners unread":             {root, store{ownerErr: fmt.Errorf("%w: down", sharing.ErrUnanswered)}, http.StatusServiceUnavailable, false},
		"an item deleted before its apply":     {relocatables["a file"], store{gone: true}, http.StatusNotFound, false},
		"SpiceDB out of reach":                 {relocatables["a file"], store{applyErr: errors.New("down")}, http.StatusServiceUnavailable, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := c.on.share(t, &engine{allowed: sharer}, &c.store, "revoke", `{`+holderBody("user", "paula")+`}`, c.on.row)
			expectProblem(t, w, c.status)
			var p web.Problem
			if err := p.UnmarshalJSON(w.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if recorded := p.Type == items.NotAppliedType && p.Extras["id"] == c.on.id; recorded != c.recorded {
				t.Errorf("the problem is %+v; it says the change is recorded: %v, want %v", p, recorded, c.recorded)
			}
		})
	}
	t.Run("a group that doesn't exist", func(t *testing.T) {
		st := &store{groupErr: groups.ErrNotFound}
		w := relocatables["a file"].share(t, &engine{allowed: sharer}, st, "grant", `{`+holderBody("group", groupID)+`,"role":"viewer"}`, fileRow())
		expectProblem(t, w, http.StatusNotFound)
		if !strings.Contains(w.Body.String(), "no group has that id") {
			t.Errorf("the body doesn't say the group is what is missing: %s", w.Body)
		}
		st.expect(t, fmt.Sprintf("hold at %d %s", fileVersion, fileID), "hold group "+groupID)
	})
	t.Run("a failed commit", func(t *testing.T) {
		st := &store{commitErr: sqlate.ErrConnectionFailed}
		w := relocatables["a file"].share(t, &engine{allowed: sharer}, st, "revoke", `{`+holderBody("user", "paula")+`}`, fileRow())
		expectProblem(t, w, http.StatusInternalServerError)
		if !strings.Contains(w.Body.String(), "may be recorded") {
			t.Errorf("the body doesn't say the change may be recorded: %s", w.Body)
		}
	})
}
