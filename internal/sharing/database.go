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
	recordStmt           query.Statement
	newestStmt           query.Rows[newestEntry]
	lockOwnersStmt       query.Statement
}

type newestEntry struct {
	holderID string
	role     Role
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
		recordStmt:           stmts.Statement("record"),
		newestStmt:           stmts.Statement("newest").Scan(scanNewest),
		lockOwnersStmt:       stmts.Statement("lock_owners"),
	}, nil
}

func scanDirectory(row query.Row) (directory, error) {
	var d directory
	err := row.Scan(&d.id, &d.restricted)
	return d, err
}

func scanNewest(row query.Row) (newestEntry, error) {
	var e newestEntry
	err := row.Scan(&e.holderID, &e.role)
	return e, err
}

func (st *store) verify(ctx context.Context, sess sqlate.Session) error {
	return st.stmts.Verify(ctx, sess)
}

func (st *store) directoriesAbove(ctx context.Context, sess sqlate.Session, item access.Resource) ([]directory, error) {
	return st.directoriesAboveStmt.All(ctx, sess, query.Args{"kind": item.Type, "id": item.ID})
}

func (st *store) record(ctx context.Context, sess sqlate.Session, e Entry) error {
	_, err := st.recordStmt.Exec(ctx, sess, query.Args{
		"item_type": e.On.Type, "item_id": e.On.ID,
		"holder_type": e.Holder.Type, "holder_id": e.Holder.ID,
		"role": string(e.Role), "changed_by": e.By,
	})
	return err
}

func (st *store) newest(ctx context.Context, sess sqlate.Session, item access.Resource, holderType string, holderIDs ...string) (map[string]Role, error) {
	entries, err := st.newestStmt.All(ctx, sess, query.Args{
		"item_type": item.Type, "item_id": item.ID, "holder_type": holderType, "holder_ids": holderIDs,
	})
	roles := make(map[string]Role, len(entries))
	for _, e := range entries {
		roles[e.holderID] = e.role
	}
	return roles, err
}

func (st *store) lockOwners(ctx context.Context, sess sqlate.Session) error {
	_, err := st.lockOwnersStmt.Exec(ctx, sess, query.Args{})
	return err
}
