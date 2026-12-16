package tree

import (
	"context"
	"embed"
	"fmt"

	blobfspg "github.com/standards-lab/blobfs/postgres"
	messagingpg "github.com/standards-lab/go-messaging/postgres"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/migrate"
	"github.com/standards-lab/sqlate/query"
)

const (
	// Source is the spike's migration set's name and the prefix of every
	// object the set owns.
	Source = "spike"

	// Table is the history table the spike's migrations are recorded in,
	// apart from blobfs's and go-messaging's.
	Table = "spike_schema_version"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

//go:embed statements/*.sql
var statementFiles embed.FS

type store struct {
	stmts                 *query.Statements
	recordRestrictionStmt query.Statement
	liftRestrictionStmt   query.Statement
	restrictedStmt        query.Rows[string]
	placementStmt         query.Rows[Placement]
	holdStmt              query.Rows[int64]
	holdFileStmt          query.Rows[int64]
	levelStmt             query.Rows[int64]
	heightStmt            query.Rows[int64]
}

func newStore(catalog *query.Catalog, dialect sqlate.Dialect) (*store, error) {
	stmts, err := catalog.Compile(statementFiles, "statements", dialect)
	if err != nil {
		return nil, fmt.Errorf("tree: %w", err)
	}
	return &store{
		stmts:                 stmts,
		recordRestrictionStmt: stmts.Statement("record_restriction"),
		liftRestrictionStmt:   stmts.Statement("lift_restriction"),
		restrictedStmt:        stmts.Statement("restricted_directories").Scan(query.Scalar[string]),
		placementStmt:         stmts.Statement("placement").Scan(scanPlacement),
		holdStmt:              stmts.Statement("hold").Scan(query.Scalar[int64]),
		holdFileStmt:          stmts.Statement("hold_file").Scan(query.Scalar[int64]),
		levelStmt:             stmts.Statement("level").Scan(query.Scalar[int64]),
		heightStmt:            stmts.Statement("height").Scan(query.Scalar[int64]),
	}, nil
}

func scanPlacement(row query.Row) (Placement, error) {
	var p Placement
	err := row.Scan(&p.ID, &p.ParentID, &p.Name, &p.Version, &p.Deleting, &p.Restricted)
	return p, err
}

func (st *store) migrate(ctx context.Context, db *sqlate.DB) error {
	blobfsSet, err := blobfspg.Migrations()
	if err != nil {
		return err
	}
	messagingSet, err := messagingpg.Migrations()
	if err != nil {
		return err
	}
	files, err := migrate.Files(migrationFiles, "migrations")
	if err != nil {
		return fmt.Errorf("tree: %w", err)
	}
	own := migrate.Set{Name: Source, Table: Table, Migrations: files}
	migrator, err := migrate.New(db, []migrate.Set{blobfsSet, messagingSet, own}, migrate.Options{})
	if err != nil {
		return err
	}
	return migrator.Up(ctx)
}

func (st *store) Verify(ctx context.Context, sess sqlate.Session) error {
	return st.stmts.Verify(ctx, sess)
}

func (st *store) recordRestriction(ctx context.Context, sess sqlate.Session, directoryID string) error {
	_, err := st.recordRestrictionStmt.Exec(ctx, sess, query.Args{"directory_id": directoryID})
	return err
}

func (st *store) liftRestriction(ctx context.Context, sess sqlate.Session, directoryID string) error {
	_, err := st.liftRestrictionStmt.Exec(ctx, sess, query.Args{"directory_id": directoryID})
	return err
}

func (st *store) restricted(ctx context.Context, sess sqlate.Session) ([]string, error) {
	return st.restrictedStmt.All(ctx, sess, query.Args{})
}

func (st *store) placement(ctx context.Context, sess sqlate.Session, directoryID string) (Placement, error) {
	return st.placementStmt.One(ctx, sess, query.Args{"id": directoryID})
}

func (st *store) hold(ctx context.Context, sess sqlate.Session, directoryID string) (int64, error) {
	return st.holdStmt.One(ctx, sess, query.Args{"id": directoryID})
}

func (st *store) holdFile(ctx context.Context, sess sqlate.Session, fileID string) (int64, error) {
	return st.holdFileStmt.One(ctx, sess, query.Args{"id": fileID})
}

func (st *store) level(ctx context.Context, sess sqlate.Session, directoryID string) (int64, error) {
	return st.levelStmt.One(ctx, sess, query.Args{"id": directoryID})
}

func (st *store) height(ctx context.Context, sess sqlate.Session, directoryID string, most int) (int64, error) {
	return st.heightStmt.One(ctx, sess, query.Args{"id": directoryID, "most": most})
}
