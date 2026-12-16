package sharing

import (
	"context"
	"embed"
	"fmt"

	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/query"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

//go:embed statements/*.sql
var statementFiles embed.FS

type store struct {
	stmts                *query.Statements
	directoriesAboveStmt query.Rows[directory]
}

type directory struct {
	id         string
	restricted bool
}

func newStore() (*store, error) {
	catalog, err := query.NewCatalog()
	if err != nil {
		return nil, fmt.Errorf("sharing: %w", err)
	}
	stmts, err := catalog.Compile(statementFiles, "statements", sqlatepg.Dialect{})
	if err != nil {
		return nil, fmt.Errorf("sharing: %w", err)
	}
	return &store{
		stmts:                stmts,
		directoriesAboveStmt: stmts.Statement("directories_above").Scan(scanDirectory),
	}, nil
}

func scanDirectory(row query.Row) (directory, error) {
	var d directory
	err := row.Scan(&d.id, &d.restricted)
	return d, err
}

func (st *store) verify(ctx context.Context, sess sqlate.Session) error {
	return st.stmts.Verify(ctx, sess)
}

func (st *store) directoriesAbove(ctx context.Context, sess sqlate.Session, item access.Resource) ([]directory, error) {
	return st.directoriesAboveStmt.All(ctx, sess, query.Args{"kind": item.Type, "id": item.ID})
}
