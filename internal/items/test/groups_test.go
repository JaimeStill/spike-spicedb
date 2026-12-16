package items_test

import (
	"database/sql/driver"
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
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/items"
)

const (
	onRoot      = "directory:" + blobfs.RootID
	groupTarget = "/api/groups/" + groupID
	innerID     = "01a2b3c4-0000-4000-8000-0000000000b1"
)

var administers = map[string]bool{"administer_groups": true}

func groupRow() sqltest.Response {
	return sqltest.Response{Columns: []string{"id", "name"}, Rows: [][]driver.Value{{groupID, "staff"}}}
}

func memberBody(kind, id string) string {
	return fmt.Sprintf(`{"member":{"kind":%q,"id":%q}}`, kind, id)
}

var groupOperations = map[string]struct {
	method, target, body string
	status               int
	answer               string
	steps                []string
}{
	"a create": {http.MethodPost, "/api/groups", `{"name":"staff"}`, http.StatusCreated,
		`{"id":"` + groupID + `","name":"staff"}`, []string{"create group staff"}},
	"a rename": {http.MethodPost, groupTarget + "/rename", `{"name":"everyone"}`, http.StatusNoContent, "",
		[]string{"rename group to everyone " + groupID}},
	"an add": {http.MethodPost, groupTarget + "/add", memberBody("user", "nora"), http.StatusNoContent, "",
		[]string{"hold group " + groupID, `log that olivia made user:nora# "member" on ` + groupID, "record " + groupID, "apply " + groupID}},
	"a removal": {http.MethodPost, groupTarget + "/remove", memberBody("user", "nora"), http.StatusNoContent, "",
		[]string{"hold group " + groupID, `log that olivia made user:nora# "" on ` + groupID, "record " + groupID, "apply " + groupID}},
	"a nesting": {http.MethodPost, groupTarget + "/add", memberBody("group", innerID), http.StatusNoContent, "",
		[]string{"hold group " + groupID, "hold group " + innerID, "nest " + innerID + " in " + groupID,
			"log that olivia made group:" + innerID + `#member "member" on ` + groupID, "record " + groupID, "apply " + groupID}},
	"an unnesting": {http.MethodPost, groupTarget + "/remove", memberBody("group", innerID), http.StatusNoContent, "",
		[]string{"hold group " + groupID, "take " + innerID + " out of " + groupID,
			"log that olivia made group:" + innerID + `#member "" on ` + groupID, "record " + groupID, "apply " + groupID}},
	"a delete": {http.MethodDelete, groupTarget, "", http.StatusNoContent, "",
		[]string{"delete group " + groupID, "clear group " + groupID, wakeGroups}},
	"the members": {http.MethodGet, groupTarget + "/members", "", http.StatusOK,
		`{"items":[{"kind":"group","id":"engineering"},{"kind":"user","id":"nora"}],"page":1,"size":50,"more":false}`, nil},
}

func sendGroup(t *testing.T, e *engine, st *store, method, target, body string, responses ...sqltest.Response) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w, _ := sendRequest(t, e, st, r, responses...)
	return w
}

func TestAnOperationOnGroupsAsksToAdministerThemOnTheRootAlone(t *testing.T) {
	for name, c := range groupOperations {
		t.Run(name, func(t *testing.T) {
			staff := access.Resource{Type: "group", ID: groupID}
			e, st := &engine{allowed: administers, held: []access.Relationship{
				{Resource: staff, Relation: "member", Subject: access.Subject{Type: "group", ID: "engineering", Relation: "member"}},
				{Resource: staff, Relation: "member", Subject: access.Subject{Type: "user", ID: "nora"}},
			}}, &store{}
			w := sendGroup(t, e, st, c.method, c.target, c.body, groupRow())
			if c.answer != "" {
				expectStatusJSON(t, w, c.status, c.answer)
			} else if w.Code != c.status || w.Body.Len() != 0 {
				t.Errorf("status %d with %q, want %d with nothing", w.Code, w.Body, c.status)
			}
			reads := []read{asked(access.Consistent(), "administer_groups", onRoot)}
			if name == "the members" {
				reads = append(reads, read{access.Consistent(), access.Subject{}, relationshipsRead, "group:" + groupID})
			}
			expectReads(t, e, reads...)
			st.expect(t, c.steps...)
		})
	}
}

func TestARefusedOperationOnGroupsIsForbiddenAndReadsNoGroup(t *testing.T) {
	everythingElse := map[string]bool{"manage": true, "share": true, "open": true, "view": true, "edit": true, "create": true}
	for name, c := range groupOperations {
		for refusal, r := range map[string]struct {
			engine engine
			status int
		}{
			"a caller with every other permission": {engine{allowed: everythingElse}, http.StatusForbidden},
			"a caller who sees nothing":            {engine{}, http.StatusForbidden},
			"no answer":                            {engine{err: errors.New("down")}, http.StatusServiceUnavailable},
		} {
			t.Run(name+", "+refusal, func(t *testing.T) {
				st := &store{groupErr: groups.ErrNotFound}
				expectProblem(t, sendGroup(t, &r.engine, st, c.method, c.target, c.body, noRow(groupRow())), r.status)
				expectReads(t, &r.engine, asked(access.Consistent(), "administer_groups", onRoot))
				st.expect(t)
			})
		}
	}
}

func TestAMissingGroupIsNotFoundToWhoMayAdministerGroups(t *testing.T) {
	for name, c := range groupOperations {
		if name == "a create" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			e := &engine{allowed: administers}
			w := sendGroup(t, e, &store{groupErr: groups.ErrNotFound}, c.method, c.target, c.body, noRow(groupRow()))
			expectProblem(t, w, http.StatusNotFound)
			expectReads(t, e, asked(access.Consistent(), "administer_groups", onRoot))
		})
	}
}

func TestATakenNameIsAConflict(t *testing.T) {
	for _, name := range []string{"a create", "a rename"} {
		t.Run(name, func(t *testing.T) {
			c := groupOperations[name]
			w := sendGroup(t, &engine{allowed: administers}, &store{groupErr: groups.ErrNameTaken}, c.method, c.target, c.body)
			expectProblem(t, w, http.StatusConflict)
			if !strings.Contains(w.Body.String(), "another group has the name") {
				t.Errorf("the problem doesn't say the name is taken: %s", w.Body)
			}
		})
	}
}

func TestANestingThatWouldPassALimitIsAConflict(t *testing.T) {
	for reason, refusal := range map[string]error{"inside itself": groups.ErrCycle, "more than 10 groups": groups.ErrChainTooLong} {
		t.Run(reason, func(t *testing.T) {
			c := groupOperations["a nesting"]
			w := sendGroup(t, &engine{allowed: administers}, &store{nestErr: refusal}, c.method, c.target, c.body)
			expectProblem(t, w, http.StatusConflict)
			if !strings.Contains(w.Body.String(), reason) {
				t.Errorf("the problem doesn't say %q: %s", reason, w.Body)
			}
		})
	}
}

func TestARemovedGroupNeedsNoUUID(t *testing.T) {
	st := &store{}
	w := sendGroup(t, &engine{allowed: administers}, st, http.MethodPost, groupTarget+"/remove", memberBody("group", "legacy/team"))
	if w.Code != http.StatusNoContent {
		t.Errorf("status %d, want %d: %s", w.Code, http.StatusNoContent, w.Body)
	}
	st.expect(t, "hold group "+groupID, "take legacy/team out of "+groupID,
		`log that olivia made group:legacy/team#member "" on `+groupID, "record "+groupID, "apply "+groupID)
}

func TestListingGroupsAsksNothing(t *testing.T) {
	const second = "01a2b3c4-0000-4000-8000-0000000000a2"
	e := &engine{}
	w := sendGroup(t, e, &store{}, http.MethodGet, "/api/groups", "", sqltest.WithTotal(sqltest.Response{
		Columns: []string{"id", "name"},
		Rows:    [][]driver.Value{{second, "engineering"}, {groupID, "staff"}},
	}, 2))
	expectJSON(t, w, `{"items":[{"id":"`+second+`","name":"engineering"},{"id":"`+groupID+`","name":"staff"}],
		"page":1,"size":50,"total":2,"more":false}`)
	expectReads(t, e)
}

func TestAMalformedRequestAboutGroupsAsksNothing(t *testing.T) {
	for name, c := range map[string]struct{ method, target, body, reason string }{
		"a create with no body":           {http.MethodPost, "/api/groups", ``, ""},
		"a create with no name":           {http.MethodPost, "/api/groups", `{}`, "name"},
		"a create with a line break":      {http.MethodPost, "/api/groups", `{"name":"a\nb"}`, "control characters"},
		"a create that chooses its id":    {http.MethodPost, "/api/groups", `{"name":"staff","id":"` + groupID + `"}`, ""},
		"a rename to nothing":             {http.MethodPost, groupTarget + "/rename", `{"name":""}`, "name"},
		"a rename of no UUID":             {http.MethodPost, "/api/groups/staff/rename", `{"name":"everyone"}`, ""},
		"an add with no member":           {http.MethodPost, groupTarget + "/add", `{}`, "member.kind"},
		"an add of a directory":           {http.MethodPost, groupTarget + "/add", memberBody("directory", directoryID), "member.kind"},
		"a removal of a directory":        {http.MethodPost, groupTarget + "/remove", memberBody("directory", directoryID), "member.kind"},
		"an add of a group by its name":   {http.MethodPost, groupTarget + "/add", memberBody("group", "staff"), "member.id"},
		"an add of a group in capitals":   {http.MethodPost, groupTarget + "/add", memberBody("group", strings.ToUpper(innerID)), "member.id"},
		"a removal of every group":        {http.MethodPost, groupTarget + "/remove", memberBody("group", "*"), "member.id"},
		"an add of every user":            {http.MethodPost, groupTarget + "/add", memberBody("user", "*"), "member.id"},
		"an add of no one":                {http.MethodPost, groupTarget + "/add", memberBody("user", ""), "member.id"},
		"an add with a role":              {http.MethodPost, groupTarget + "/add", `{"member":{"kind":"user","id":"nora"},"role":"owner"}`, ""},
		"an add to no UUID":               {http.MethodPost, "/api/groups/staff/add", memberBody("user", "nora"), ""},
		"a delete of no UUID":             {http.MethodDelete, "/api/groups/staff", "", ""},
		"the members of no UUID":          {http.MethodGet, "/api/groups/staff/members", "", ""},
		"the members by a filter":         {http.MethodGet, groupTarget + "/members?kind=user", "", "kind"},
		"too many members":                {http.MethodGet, groupTarget + "/members?size=1001", "", "size"},
		"the groups by a filter":          {http.MethodGet, "/api/groups?name=staff", "", "name"},
		"the groups from a forged cursor": {http.MethodGet, "/api/groups?cursor=forged", "", "cursor"},
		"the groups in an order it names": {http.MethodGet, "/api/groups?sort=name", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, st := &engine{allowed: administers}, &store{}
			w := sendGroup(t, e, st, c.method, c.target, c.body)
			expectProblem(t, w, http.StatusBadRequest)
			if !strings.Contains(w.Body.String(), c.reason) {
				t.Errorf("the problem doesn't name %q: %s", c.reason, w.Body)
			}
			expectReads(t, e)
			st.expect(t)
		})
	}
}

func TestAChangeToAMembershipThatStopsPartwaySaysWhatWasRecorded(t *testing.T) {
	for _, name := range []string{"an add", "a removal", "a nesting", "an unnesting"} {
		c := groupOperations[name]
		t.Run(name+" SpiceDB doesn't take", func(t *testing.T) {
			w := sendGroup(t, &engine{allowed: administers}, &store{applyErr: errors.New("down")}, c.method, c.target, c.body)
			expectProblem(t, w, http.StatusServiceUnavailable)
			var p web.Problem
			if err := p.UnmarshalJSON(w.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if p.Type != items.NotAppliedType || p.Extras["id"] != groupID {
				t.Errorf("the problem is %+v, want %s about %s", p, items.NotAppliedType, groupID)
			}
		})
		t.Run(name+" whose commit fails", func(t *testing.T) {
			w := sendGroup(t, &engine{allowed: administers}, &store{commitErr: sqlate.ErrConnectionFailed}, c.method, c.target, c.body)
			expectProblem(t, w, http.StatusInternalServerError)
			if !strings.Contains(w.Body.String(), "may be recorded") {
				t.Errorf("the body doesn't say the change may be recorded: %s", w.Body)
			}
		})
	}
}

func TestAGroupsDeleteTakesNoVersion(t *testing.T) {
	for _, ifMatch := range []string{"", `"5"`, "*"} {
		st := &store{}
		w, _ := sendRequest(t, &engine{allowed: administers}, st, deletion(t, ifMatch, groupTarget))
		expectDeleted(t, w)
		st.expect(t, groupOperations["a delete"].steps...)
	}
}

func TestAGroupsDeleteThatStopsPartwayWakesTheSweeperOnceItCommits(t *testing.T) {
	deleted := "delete group " + groupID
	for name, c := range map[string]struct {
		store   store
		status  int
		problem string
		done    []string
	}{
		"SpiceDB doesn't take it":  {store{clearErr: errors.New("down")}, http.StatusServiceUnavailable, items.NotAppliedType, []string{deleted, "clear group " + groupID, wakeGroups}},
		"the commit fails":         {store{commitErr: sqlate.ErrConnectionFailed}, http.StatusInternalServerError, "may be recorded", []string{deleted}},
		"the group is gone by now": {store{groupErr: groups.ErrNotFound}, http.StatusNotFound, "no group has that id", []string{deleted}},
	} {
		t.Run(name, func(t *testing.T) {
			w := sendGroup(t, &engine{allowed: administers}, &c.store, http.MethodDelete, groupTarget, "")
			expectProblem(t, w, c.status)
			if !strings.Contains(w.Body.String(), c.problem) || (c.status == http.StatusServiceUnavailable) != strings.Contains(w.Body.String(), `"id":"`+groupID+`"`) {
				t.Errorf("the problem lacks %q or its id: %s", c.problem, w.Body)
			}
			c.store.expect(t, c.done...)
		})
	}
}

func TestMembersThatCannotBeReadAreUnavailable(t *testing.T) {
	e := &engine{allowed: administers, err: errors.New("down"), failAt: relationshipsRead}
	w := sendGroup(t, e, &store{}, http.MethodGet, groupTarget+"/members", "", groupRow())
	expectProblem(t, w, http.StatusServiceUnavailable)
}
