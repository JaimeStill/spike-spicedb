package groups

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

var byName = query.Directives{Sort: []query.Sort{{Field: "name"}}}

type store struct {
	stmts           *query.Statements
	createStmt      query.Statement
	ensureStmt      query.Rows[Group]
	renameStmt      query.Statement
	findStmt        query.Rows[Group]
	holdStmt        query.Rows[string]
	listStmt        query.Projection[Group]
	lockNestingStmt query.Statement
	chainStmt       query.Rows[chain]
	nestStmt        query.Statement
	unnestStmt      query.Statement
	nestedStmt      query.Rows[bool]
	deleteStmt      query.Statement
	dueStmt         query.Rows[string]
	forgetStmt      query.Statement
}

type chain struct {
	cycle  bool
	groups int
}

func newStore() (*store, error) {
	catalog, err := query.NewCatalog(sqlatepg.Patterns())
	if err != nil {
		return nil, fmt.Errorf("groups: %w", err)
	}
	stmts, err := catalog.Compile(statementFiles, "statements", sqlatepg.Dialect{})
	if err != nil {
		return nil, fmt.Errorf("groups: %w", err)
	}
	return &store{
		stmts:           stmts,
		createStmt:      stmts.Statement("create"),
		ensureStmt:      stmts.Statement("ensure").Scan(scanGroup),
		renameStmt:      stmts.Statement("rename"),
		findStmt:        stmts.Statement("find").Scan(scanGroup),
		holdStmt:        stmts.Statement("hold").Scan(query.Scalar[string]),
		listStmt:        stmts.Statement("list").Project(scanGroup),
		lockNestingStmt: stmts.Statement("lock_nesting"),
		chainStmt:       stmts.Statement("chain").Scan(scanChain),
		nestStmt:        stmts.Statement("nest"),
		unnestStmt:      stmts.Statement("unnest"),
		nestedStmt:      stmts.Statement("nested").Scan(query.Scalar[bool]),
		deleteStmt:      stmts.Statement("delete"),
		dueStmt:         stmts.Statement("due").Scan(query.Scalar[string]),
		forgetStmt:      stmts.Statement("forget"),
	}, nil
}

func scanGroup(row query.Row) (Group, error) {
	var g Group
	err := row.Scan(&g.ID, &g.Name)
	return g, err
}

func scanChain(row query.Row) (chain, error) {
	var c chain
	err := row.Scan(&c.cycle, &c.groups)
	return c, err
}

func (st *store) verify(ctx context.Context, sess sqlate.Session) error {
	return query.Verify(ctx, sess, st.stmts, st.listStmt)
}

func (st *store) create(ctx context.Context, sess sqlate.Session, g Group) error {
	_, err := st.createStmt.Exec(ctx, sess, query.Args{"id": g.ID, "name": g.Name})
	return err
}

func (st *store) ensure(ctx context.Context, sess sqlate.Session, g Group) (Group, error) {
	return st.ensureStmt.One(ctx, sess, query.Args{"id": g.ID, "name": g.Name})
}

func (st *store) rename(ctx context.Context, sess sqlate.Session, g Group) (int64, error) {
	return st.renameStmt.Exec(ctx, sess, query.Args{"id": g.ID, "name": g.Name})
}

func (st *store) find(ctx context.Context, sess sqlate.Session, id string) (Group, error) {
	return st.findStmt.One(ctx, sess, query.Args{"id": id})
}

func (st *store) hold(ctx context.Context, sess sqlate.Session, id string) error {
	_, err := st.holdStmt.One(ctx, sess, query.Args{"id": id})
	return err
}

func (st *store) list(ctx context.Context, sess sqlate.Session, size int, after query.Cursor) (query.Collection[Group], error) {
	if after == "" {
		return st.listStmt.List(ctx, sess, byName, query.Page{Number: 1, Size: size})
	}
	return st.listStmt.Continue(ctx, sess, byName, after, size)
}

func (st *store) lockNesting(ctx context.Context, sess sqlate.Session) error {
	_, err := st.lockNestingStmt.Exec(ctx, sess, query.Args{})
	return err
}

func (st *store) chain(ctx context.Context, sess sqlate.Session, groupID, memberID string, most int) (chain, error) {
	return st.chainStmt.One(ctx, sess, query.Args{"group_id": groupID, "member_id": memberID, "most": most})
}

func (st *store) nest(ctx context.Context, sess sqlate.Session, groupID, memberID string) error {
	_, err := st.nestStmt.Exec(ctx, sess, query.Args{"group_id": groupID, "member_id": memberID})
	return err
}

func (st *store) unnest(ctx context.Context, sess sqlate.Session, groupID, memberID string) error {
	_, err := st.unnestStmt.Exec(ctx, sess, query.Args{"group_id": groupID, "member_id": memberID})
	return err
}

func (st *store) nested(ctx context.Context, sess sqlate.Session, groupID, memberID string) (bool, error) {
	return st.nestedStmt.One(ctx, sess, query.Args{"group_id": groupID, "member_id": memberID})
}

func (st *store) delete(ctx context.Context, sess sqlate.Session, id string) (int64, error) {
	return st.deleteStmt.Exec(ctx, sess, query.Args{"id": id})
}

func (st *store) due(ctx context.Context, sess sqlate.Session, after string, opts SweepOptions) ([]string, error) {
	return st.dueStmt.All(ctx, sess, query.Args{"after": after, "age": opts.Age.Seconds(), "most": opts.Batch})
}

func (st *store) forget(ctx context.Context, sess sqlate.Session, id string) error {
	_, err := st.forgetStmt.Exec(ctx, sess, query.Args{"id": id})
	return err
}
