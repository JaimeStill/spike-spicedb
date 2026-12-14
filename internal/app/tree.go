package app

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/blobfs/data"
	blobfspg "github.com/standards-lab/blobfs/postgres"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/migrate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/query"
)

type tree struct {
	pool  *sql.DB
	db    *sqlate.DB
	store *data.Store
}

func openTree(ctx context.Context, dsn string) (*tree, error) {
	dialect := sqlatepg.Dialect{}
	catalog, err := query.NewCatalog(sqlatepg.Patterns(), data.Patterns())
	if err != nil {
		return nil, err
	}
	store, err := data.New(catalog, dialect, data.Options{Engine: blobfspg.Engine})
	if err != nil {
		return nil, err
	}
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	t := &tree{pool: pool, db: sqlate.Wrap(pool, dialect), store: store}
	if err := t.migrate(ctx); err != nil {
		return nil, errors.Join(err, t.close())
	}
	return t, nil
}

func (t *tree) close() error {
	return t.pool.Close()
}

func (t *tree) migrate(ctx context.Context) error {
	set, err := blobfspg.Migrations()
	if err != nil {
		return err
	}
	migrator, err := migrate.New(t.db, []migrate.Set{set}, migrate.Options{})
	if err != nil {
		return err
	}
	if err := migrator.Up(ctx); err != nil {
		return err
	}
	return t.store.Verify(ctx, t.db)
}

func (t *tree) ensureDirectory(ctx context.Context, parentID, name string) (blobfs.Directory, error) {
	directory, _, err := t.store.Directories.Ensure(ctx, t.db, parentID, name, data.CreateOptions{})
	return directory, err
}

func (t *tree) ensureFile(ctx context.Context, id, directoryID, name string) (blobfs.File, error) {
	objects := discardStore{}
	file, _, err := t.store.EnsureFile(ctx, data.EnsureFileRequest{
		DB:      t.db,
		Objects: objects,
		ID:      id,
		Body:    strings.NewReader(name),
		Size:    int64(len(name)),
		Begin: func(tx *sqlate.Tx) (blobfs.File, data.WriteOutcome, error) {
			spec := data.FileSpec{DirectoryID: directoryID, Name: name, ContentType: "text/markdown"}
			return t.store.Files.Ensure(ctx, tx, objects, spec, data.CreateOptions{ID: id})
		},
	})
	return file, err
}

type discardStore struct{}

func (discardStore) ValidateKey(string) error { return nil }

func (discardStore) PutObject(_ context.Context, key string, body io.Reader, contentType string, _ int64) (blobfs.Object, error) {
	size, err := io.Copy(io.Discard, body)
	return blobfs.Object{Size: size, ContentType: contentType, ETag: key}, err
}

func (discardStore) DeleteObject(context.Context, string) error { return nil }
