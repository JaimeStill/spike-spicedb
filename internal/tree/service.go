package tree

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/blobfs/data"
	blobfspg "github.com/standards-lab/blobfs/postgres"
	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/query"
)

const idleConnections = 32

// Service is the tree in PostgreSQL: blobfs's directories and files and the
// restricted directories. Its methods are safe for concurrent use.
type Service struct {
	pool  *sql.DB
	db    *sqlate.DB
	blobs *data.Store
	store *store
}

// New opens the PostgreSQL that dsn names, applies blobfs's migrations and
// then the spike's, and verifies every statement against the schema. Its
// pool keeps up to 32 connections open between uses, so concurrent writers
// reuse them rather than open one for each write. The caller closes the
// Service.
func New(ctx context.Context, dsn string) (*Service, error) {
	dialect := sqlatepg.Dialect{}
	catalog, err := query.NewCatalog(sqlatepg.Patterns(), data.Patterns())
	if err != nil {
		return nil, err
	}
	blobs, err := data.New(catalog, dialect, data.Options{Engine: blobfspg.Engine})
	if err != nil {
		return nil, err
	}
	st, err := newStore(catalog, dialect)
	if err != nil {
		return nil, err
	}
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	pool.SetMaxIdleConns(idleConnections)
	s := &Service{pool: pool, db: sqlate.Wrap(pool, dialect), blobs: blobs, store: st}
	if err := s.migrate(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// Close closes the database's connections.
func (s *Service) Close() error {
	return s.pool.Close()
}

// DB returns the session over the tree's database, for the statements of
// packages that read the tree.
func (s *Service) DB() *sqlate.DB {
	return s.db
}

func (s *Service) migrate(ctx context.Context) error {
	if err := s.store.migrate(ctx, s.db); err != nil {
		return err
	}
	return query.Verify(ctx, s.db, s.blobs, s.store)
}

// Directory returns the directory with id.
func (s *Service) Directory(ctx context.Context, id string) (blobfs.Directory, error) {
	return s.blobs.Directories.Find(ctx, s.db, id)
}

// EnsureDirectory returns the directory named name in the directory with
// parentID, creating it when it is absent.
func (s *Service) EnsureDirectory(ctx context.Context, parentID, name string) (blobfs.Directory, error) {
	directory, _, err := s.blobs.Directories.Ensure(ctx, s.db, parentID, name, data.CreateOptions{})
	return directory, err
}

// EnsureFile returns the file with id, named name in the directory with
// directoryID, creating it when it is absent.
func (s *Service) EnsureFile(ctx context.Context, id, directoryID, name string) (blobfs.File, error) {
	objects := discardStore{}
	file, _, err := s.blobs.EnsureFile(ctx, data.EnsureFileRequest{
		DB:      s.db,
		Objects: objects,
		ID:      id,
		Body:    strings.NewReader(name),
		Size:    int64(len(name)),
		Begin: func(tx *sqlate.Tx) (blobfs.File, data.WriteOutcome, error) {
			spec := data.FileSpec{DirectoryID: directoryID, Name: name, ContentType: "text/plain"}
			return s.blobs.Files.Ensure(ctx, tx, objects, spec, data.CreateOptions{ID: id})
		},
	})
	return file, err
}

// Restrict records the directory with directoryID as restricted. Recording
// one already recorded changes nothing.
func (s *Service) Restrict(ctx context.Context, directoryID string) error {
	if err := s.store.recordRestriction(ctx, s.db, directoryID); err != nil {
		return fmt.Errorf("tree: restrict %s: %w", directoryID, err)
	}
	return nil
}

// Unrestrict removes the directory's restriction, so it inherits. A
// directory that isn't restricted is left as it is.
func (s *Service) Unrestrict(ctx context.Context, directoryID string) error {
	if err := s.store.liftRestriction(ctx, s.db, directoryID); err != nil {
		return fmt.Errorf("tree: unrestrict %s: %w", directoryID, err)
	}
	return nil
}

// Restricted returns the id of every restricted directory, in no set order.
func (s *Service) Restricted(ctx context.Context) ([]string, error) {
	ids, err := s.store.restricted(ctx, s.db)
	if err != nil {
		return nil, fmt.Errorf("tree: read the restricted directories: %w", err)
	}
	return ids, nil
}
