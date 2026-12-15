package items

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"

	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/query"
)

//go:embed statements/*.sql
var statementFiles embed.FS

type store struct {
	stmts             *query.Statements
	openDirectoryStmt query.Rows[Directory]
	openFileStmt      query.Rows[File]
}

func newStore() (*store, error) {
	catalog, err := query.NewCatalog()
	if err != nil {
		return nil, fmt.Errorf("items: %w", err)
	}
	stmts, err := catalog.Compile(statementFiles, "statements", sqlatepg.Dialect{})
	if err != nil {
		return nil, fmt.Errorf("items: %w", err)
	}
	return &store{
		stmts:             stmts,
		openDirectoryStmt: stmts.Statement("open_directory").Scan(scanDirectory),
		openFileStmt:      stmts.Statement("open_file").Scan(scanFile),
	}, nil
}

func scanDirectory(row query.Row) (Directory, error) {
	var d Directory
	err := row.Scan(&d.ID, &d.ParentID, &d.Name, &d.Version, &d.Restricted)
	return d, err
}

func scanFile(row query.Row) (File, error) {
	var f File
	err := row.Scan(&f.ID, &f.ParentID, &f.Name, &f.Version, &f.Type, &f.Size)
	return f, err
}

func (st *store) verify(ctx context.Context, sess sqlate.Session) error {
	return st.stmts.Verify(ctx, sess)
}

func (st *store) openDirectory(ctx context.Context, sess sqlate.Session, id string) (Directory, error) {
	return found(st.openDirectoryStmt.One(ctx, sess, query.Args{"id": id}))
}

func (st *store) openFile(ctx context.Context, sess sqlate.Session, id string) (File, error) {
	return found(st.openFileStmt.One(ctx, sess, query.Args{"id": id}))
}

func found[T any](record T, err error) (T, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return record, ErrNotFound
	}
	return record, err
}
