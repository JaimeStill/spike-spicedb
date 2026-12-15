package lists

import (
	"context"
	"embed"
	"fmt"

	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/query"
)

//go:embed statements/*.sql
var statementFiles embed.FS

//go:embed patterns/*.sql
var patternFiles embed.FS

const patternNamespace = "lists"

var byName = query.Directives{Sort: []query.Sort{{Field: "name"}, {Field: "kind"}}}

type store struct {
	stmts                  *query.Statements
	directoryPageStmt      query.Projection[Entry]
	restrictedChildrenStmt query.Rows[string]
	sharedWithMeStmt       query.Projection[Entry]
	searchStmt             query.Projection[Entry]
}

func newStore() (*store, error) {
	catalog, err := query.NewCatalog(sqlatepg.Patterns(), query.Publish(patternNamespace, patternFiles, "patterns"))
	if err != nil {
		return nil, fmt.Errorf("lists: %w", err)
	}
	stmts, err := catalog.Compile(statementFiles, "statements", sqlatepg.Dialect{})
	if err != nil {
		return nil, fmt.Errorf("lists: %w", err)
	}
	return &store{
		stmts:                  stmts,
		directoryPageStmt:      stmts.Statement("directory_page").Project(scanEntry),
		restrictedChildrenStmt: stmts.Statement("restricted_children").Scan(query.Scalar[string]),
		sharedWithMeStmt:       stmts.Statement("shared_with_me").Project(scanEntry),
		searchStmt:             stmts.Statement("search").Project(scanEntry),
	}, nil
}

func scanEntry(row query.Row) (Entry, error) {
	var e Entry
	var kind string
	err := row.Scan(&e.ID, &e.Name, &kind, &e.NameOnly)
	e.Kind = Kind(kind)
	return e, err
}

func (st *store) verify(ctx context.Context, sess sqlate.Session) error {
	return query.Verify(ctx, sess, st.stmts, st.directoryPageStmt, st.sharedWithMeStmt, st.searchStmt)
}

func (st *store) restrictedChildren(ctx context.Context, sess sqlate.Session, directoryID string) ([]string, error) {
	return st.restrictedChildrenStmt.All(ctx, sess, query.Args{"directory_id": directoryID})
}

func (st *store) directoryPage(ctx context.Context, sess sqlate.Session, directoryID string, opened, nameOnly []string, size int, after query.Cursor) (query.Collection[Entry], error) {
	args := query.Args{"directory_id": directoryID, "opened": opened, "name_only": nameOnly}
	if after == "" {
		return st.directoryPageStmt.List(ctx, sess, byName, query.Page{Number: 1, Size: size}, args)
	}
	return st.directoryPageStmt.Continue(ctx, sess, byName, after, size, args)
}

func (st *store) sharedWithMe(ctx context.Context, sess sqlate.Session, directories, files []string, size int, after query.Cursor) (query.Collection[Entry], error) {
	args := query.Args{"directories": directories, "files": files}
	if after == "" {
		return st.sharedWithMeStmt.List(ctx, sess, byName, query.Page{Number: 1, Size: size}, args)
	}
	return st.sharedWithMeStmt.Continue(ctx, sess, byName, after, size, args)
}

func (st *store) search(ctx context.Context, sess sqlate.Session, pattern string, directories, files, owned []string, size int, after query.Cursor) (query.Collection[Entry], error) {
	args := query.Args{"pattern": pattern, "directories": directories, "files": files, "owned": owned}
	if after == "" {
		return st.searchStmt.List(ctx, sess, byName, query.Page{Number: 1, Size: size}, args)
	}
	return st.searchStmt.Continue(ctx, sess, byName, after, size, args)
}
