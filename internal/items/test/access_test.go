package items_test

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/standards-lab/sqlate/sqltest"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

var accessRoutes = map[string]struct {
	target string
	row    sqltest.Response
	on     string
}{
	"a directory": {"/api/directories/" + directoryID + "/access", directoryRow(true), "directory:" + directoryID},
	"a file":      {"/api/files/" + fileID + "/access", fileRow(), "file:" + fileID},
}

func directoriesAbove(rows ...[]driver.Value) sqltest.Response {
	return sqltest.Response{Columns: []string{"id", "restricted"}, Rows: rows}
}

func TestWhoHasAccessAsksForShareAloneThenReadsTheGrants(t *testing.T) {
	e := &engine{allowed: map[string]bool{"share": true}, held: []access.Relationship{
		{Relation: "parent", Subject: access.Subject{Type: "directory", ID: parentID}},
		{Relation: "owner", Subject: access.Subject{Type: "group", ID: "admins", Relation: "member"}},
	}}
	w, _ := serve(t, e, accessRoutes["a directory"].target, directoryRow(true),
		directoriesAbove([]driver.Value{directoryID, true}, []driver.Value{parentID, false}))
	holder := `{"holder":{"kind":"group","id":"admins"},"role":"owner","on":{"kind":"directory","id":"%s"},"manage_only":%t}`
	expectJSON(t, w, `{"items":[`+fmt.Sprintf(holder, directoryID, false)+`,`+fmt.Sprintf(holder, parentID, true)+`],"page":1,"size":50,"more":false}`)
	expectReads(t, e,
		asked(access.Consistent(), "share", "directory:"+directoryID),
		read{access.Consistent(), access.Subject{}, relationshipsRead, "directory:" + directoryID},
		read{access.Consistent(), access.Subject{}, relationshipsRead, "directory:" + parentID})

	e = &engine{allowed: map[string]bool{"share": true}}
	w, _ = serve(t, e, accessRoutes["a file"].target, fileRow(), directoriesAbove([]driver.Value{directoryID, false}))
	expectJSON(t, w, `{"items":[],"page":1,"size":50,"more":false}`)
	expectReads(t, e,
		asked(access.Consistent(), "share", "file:"+fileID),
		read{access.Consistent(), access.Subject{}, relationshipsRead, "file:" + fileID},
		read{access.Consistent(), access.Subject{}, relationshipsRead, "directory:" + directoryID})
}

func TestWhoHasAccessIsRefusedAsAnyOperationIs(t *testing.T) {
	for name, route := range accessRoutes {
		for allowed, want := range map[string]struct {
			status int
			asked  []string
		}{
			"nothing": {http.StatusNotFound, []string{"share", "open", "manage"}},
			"open":    {http.StatusForbidden, []string{"share", "open"}},
			"manage":  {http.StatusForbidden, []string{"share", "open", "manage"}},
		} {
			for _, query := range []string{"", "?cursor=forged"} {
				t.Run(name+query+", allowed "+allowed, func(t *testing.T) {
					e := &engine{allowed: map[string]bool{allowed: true}}
					w, _ := serve(t, e, route.target+query, route.row)
					expectProblem(t, w, want.status)
					var reads []read
					for _, permission := range want.asked {
						reads = append(reads, asked(access.Consistent(), permission, route.on))
					}
					expectReads(t, e, reads...)
				})
			}
		}
		t.Run(name+", missing", func(t *testing.T) {
			e := &engine{allowed: map[string]bool{"share": true}}
			w, _ := serve(t, e, route.target, noRow(route.row))
			expectProblem(t, w, http.StatusNotFound)
			expectReads(t, e)
		})
	}
}

func TestWhoHasAccessFailsAsItsCauseSays(t *testing.T) {
	route, above := accessRoutes["a file"], directoriesAbove([]driver.Value{directoryID, false})
	for name, c := range map[string]struct {
		query  string
		engine engine
		above  sqltest.Response
		want   int
	}{
		"a forged cursor":         {"?cursor=forged", engine{}, above, http.StatusBadRequest},
		"the check fails":         {"", engine{err: errors.New("down"), failAt: "share"}, above, http.StatusServiceUnavailable},
		"the read fails":          {"", engine{err: errors.New("down"), failAt: relationshipsRead}, above, http.StatusServiceUnavailable},
		"the item has since gone": {"", engine{}, directoriesAbove(), http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			e := c.engine
			e.allowed = map[string]bool{"share": true}
			w, _ := serve(t, &e, route.target+c.query, route.row, c.above)
			expectProblem(t, w, c.want)
		})
	}
}
