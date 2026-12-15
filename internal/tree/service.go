package tree

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/blobfs/data"
	blobfspg "github.com/standards-lab/blobfs/postgres"
	messagingpg "github.com/standards-lab/go-messaging/postgres"
	"github.com/standards-lab/sqlate"
	sqlatepg "github.com/standards-lab/sqlate/postgres"
	"github.com/standards-lab/sqlate/query"
)

// Service is the tree in PostgreSQL: blobfs's directories and files and the
// restricted directories. Its methods are safe for concurrent use.
type Service struct {
	db    *sqlate.DB
	blobs *data.Store
	store *store
}

// New returns the Service over the PostgreSQL that pool reaches. It compiles
// the statements and performs no I/O; Start must succeed before any other
// method is called. The caller sizes pool, and closes it once done with the
// Service. A nil pool panics.
func New(pool *sql.DB) (*Service, error) {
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
	return &Service{db: sqlate.Wrap(pool, dialect), blobs: blobs, store: st}, nil
}

// Start applies blobfs's migrations, then go-messaging's, then the spike's,
// and verifies every statement of the three against the schema. Its error
// says whether the migration or the verification failed.
func (s *Service) Start(ctx context.Context) error {
	if err := s.store.migrate(ctx, s.db); err != nil {
		return fmt.Errorf("tree: migrate: %w", err)
	}
	if err := messagingpg.Verify(ctx, s.db); err != nil {
		return fmt.Errorf("tree: verify go-messaging: %w", err)
	}
	if err := query.Verify(ctx, s.db, s.blobs, s.store); err != nil {
		return fmt.Errorf("tree: verify: %w", err)
	}
	return nil
}

// DB returns the session over the tree's database, for the statements of
// packages that read the tree and for the transactions of its changes.
func (s *Service) DB() *sqlate.DB {
	return s.db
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

// Placement returns the placement of the directory with directoryID, read
// through session. A missing directory is blobfs.ErrNotFound.
func (s *Service) Placement(ctx context.Context, session sqlate.Session, directoryID string) (Placement, error) {
	p, err := s.store.placement(ctx, session, directoryID)
	if errors.Is(err, sql.ErrNoRows) {
		err = blobfs.ErrNotFound
	}
	if err != nil {
		return Placement{}, fmt.Errorf("tree: placement of %s: %w", directoryID, err)
	}
	return p, nil
}

// Hold keeps the directory with directoryID from being moved, renamed, or
// marked for deletion until session's transaction ends, so session must be
// one. It waits for a transaction that is doing so, then compares versions: a
// directory no longer at version is [ErrStale], and a missing one is
// blobfs.ErrNotFound. Holders of one directory don't wait on each other.
func (s *Service) Hold(ctx context.Context, session sqlate.Session, directoryID string, version int64) error {
	current, err := s.store.holdDirectory(ctx, session, directoryID)
	if errors.Is(err, sql.ErrNoRows) {
		err = blobfs.ErrNotFound
	}
	if err == nil && current != version {
		err = fmt.Errorf("%w: it was at %d and is at %d", ErrStale, version, current)
	}
	if err != nil {
		return fmt.Errorf("tree: hold %s: %w", directoryID, err)
	}
	return nil
}

// Restrict records the directory with directoryID as restricted, through
// session. Recording one already recorded changes nothing. A missing
// directory is blobfs.ErrNotFound.
func (s *Service) Restrict(ctx context.Context, session sqlate.Session, directoryID string) error {
	err := s.store.recordRestriction(ctx, session, directoryID)
	if errors.Is(err, sqlate.ErrForeignKeyViolation) {
		err = blobfs.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tree: restrict %s: %w", directoryID, err)
	}
	return nil
}

// Unrestrict removes the directory's restriction through session, so it
// inherits. A directory that isn't restricted is left as it is.
func (s *Service) Unrestrict(ctx context.Context, session sqlate.Session, directoryID string) error {
	if err := s.store.liftRestriction(ctx, session, directoryID); err != nil {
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
