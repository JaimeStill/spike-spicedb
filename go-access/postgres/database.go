package postgres

import (
	"context"
	"embed"

	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/query"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

//go:embed statements/*.sql
var statementFiles embed.FS

type store struct {
	stmts        *query.Statements
	lockItemStmt query.Statement
}

func newStore(dialect sqlate.Dialect) *store {
	stmts := query.MustCatalog().MustCompile(statementFiles, "statements", dialect)
	return &store{stmts: stmts, lockItemStmt: stmts.Statement("lock_item")}
}

func (st *store) verify(ctx context.Context, sess sqlate.Session) error {
	return st.stmts.Verify(ctx, sess)
}

func (st *store) lockItem(ctx context.Context, sess sqlate.Session, item access.Resource) error {
	_, err := st.lockItemStmt.Exec(ctx, sess, query.Args{"type": item.Type, "id": item.ID})
	return err
}
