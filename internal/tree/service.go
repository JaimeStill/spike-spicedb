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

// CreateDirectory creates the directory named name in the directory with
// parentID, through session, and returns it. It inherits access. A name that
// blobfs refuses is blobfs.ErrInvalidName, and one that another directory
// there holds is blobfs.ErrNameTaken, or blobfs.ErrDeleting while that
// directory is being deleted. A missing parent is blobfs.ErrNotFound, and one
// being deleted blobfs.ErrDeleting.
func (s *Service) CreateDirectory(ctx context.Context, session sqlate.Session, parentID, name string) (blobfs.Directory, error) {
	return s.blobs.Directories.Create(ctx, session, parentID, name, data.CreateOptions{})
}

// CreateFile creates the file named name, of the media type contentType, in
// the directory with directoryID, through session, and returns it. The file
// is available at once, with no contents, so session must be a transaction:
// outside one, a failure can leave it pending. Its errors are
// [Service.CreateDirectory]'s, with the name compared among files.
func (s *Service) CreateFile(ctx context.Context, session sqlate.Session, directoryID, name, contentType string) (blobfs.File, error) {
	spec := data.FileSpec{DirectoryID: directoryID, Name: name, ContentType: contentType}
	pending, err := s.blobs.Files.Create(ctx, session, discardStore{}, spec, data.CreateOptions{})
	if err != nil {
		return blobfs.File{}, err
	}
	return s.blobs.Files.Complete(ctx, session, pending.ID, pending.Version, blobfs.Object{ContentType: contentType, ETag: pending.Key})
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

// FilePlacement returns the placement of the file with fileID, read through
// session. A missing file is blobfs.ErrNotFound.
func (s *Service) FilePlacement(ctx context.Context, session sqlate.Session, fileID string) (Placement, error) {
	f, err := s.blobs.Files.Find(ctx, session, fileID)
	if err != nil {
		return Placement{}, fmt.Errorf("tree: placement of file %s: %w", fileID, err)
	}
	return Placement{ID: f.ID, ParentID: &f.DirectoryID, Name: f.Name, Version: f.Version, Deleting: f.Status == blobfs.StatusDeleting}, nil
}

// MoveDirectory moves the directory placed at from into the directory with
// parentID as name, in tx, and returns it; with its own parent's id it renames
// it. What it holds moves with it. It takes the tree lock until tx ends.
//
// A directory no longer at from's version is [ErrVersionMismatch], and one
// that is missing or being deleted blobfs.ErrNotFound. A parentID that is the
// directory or beneath it is blobfs.ErrCycle, and from the root
// blobfs.ErrRootDirectory. The name and the parent are refused as
// [Service.CreateDirectory] refuses them.
func (s *Service) MoveDirectory(ctx context.Context, tx *sqlate.Tx, from Placement, parentID, name string) (blobfs.Directory, error) {
	moved, err := s.blobs.Directories.Move(ctx, tx, from.ID, data.DirectoryMove{ParentID: parentID, Name: name, Version: from.Version})
	return moved, from.refused(err)
}

// MoveFile moves the file placed at from into the directory with directoryID
// as name, through session, and returns it; with its own directory's id it
// renames it. Its errors are [Service.MoveDirectory]'s for a directory below
// the root, except that a file makes no cycle, and it takes no tree lock.
func (s *Service) MoveFile(ctx context.Context, session sqlate.Session, from Placement, directoryID, name string) (blobfs.File, error) {
	moved, err := s.blobs.Files.Move(ctx, session, from.ID, data.FileMove{DirectoryID: directoryID, Name: name, Version: from.Version})
	return moved, from.refused(err)
}

// DeleteFile marks the file with fileID as being deleted, in tx. From tx's
// commit, no list holds the file and every operation on it is refused, and
// [Service.PurgeFile] can remove its row. Two deletes of one file run one at a
// time, and only the first succeeds.
//
// A file no longer at version is [ErrVersionMismatch], and one that is missing
// or already being deleted, alone or with its directory, blobfs.ErrNotFound.
func (s *Service) DeleteFile(ctx context.Context, tx *sqlate.Tx, fileID string, version int64) error {
	expected := data.VersionOptions{Version: version}
	err := s.blobs.Files.Hold(ctx, tx, fileID, expected)
	if err == nil {
		_, err = s.blobs.Files.Delete(ctx, tx, fileID, expected)
	}
	if errors.Is(err, blobfs.ErrDeleting) {
		err = fmt.Errorf("%w: %v", blobfs.ErrNotFound, err)
	}
	if err = (Placement{ID: fileID}).refused(err); err != nil {
		return fmt.Errorf("tree: delete file %s: %w", fileID, err)
	}
	return nil
}

// DeleteDirectory marks the directory with directoryID, and every directory and
// file beneath it, as being deleted, in tx. From tx's commit, no list holds any
// of them and every operation on them is refused, and [Service.Sweep] removes
// their rows, the directory's last. It takes the tree lock until tx ends, before
// it changes a row, so two deletes of one directory run one at a time, and only
// the first succeeds.
//
// A directory no longer at version is [ErrVersionMismatch], one that is missing
// or already being deleted blobfs.ErrNotFound, and the root
// blobfs.ErrRootDirectory. None of them marks anything.
func (s *Service) DeleteDirectory(ctx context.Context, tx *sqlate.Tx, directoryID string, version int64) error {
	marked, err := s.blobs.Directories.MarkDeleting(ctx, tx, directoryID, data.VersionOptions{Version: version})
	if err == nil && marked.Directories == 0 {
		err = blobfs.ErrNotFound
	}
	if err = (Placement{ID: directoryID}).refused(err); err != nil {
		return fmt.Errorf("tree: delete directory %s: %w", directoryID, err)
	}
	return nil
}

// PurgeFile removes the row of the file with fileID, which a committed
// [Service.DeleteFile] marked, through session, so its name is free in its
// directory. A row already gone is success. The caller first clears what
// depends on the file.
func (s *Service) PurgeFile(ctx context.Context, session sqlate.Session, fileID string) error {
	if err := s.blobs.Files.Purge(ctx, session, fileID); err != nil {
		return fmt.Errorf("tree: purge file %s: %w", fileID, err)
	}
	return nil
}

// Sweep runs one pass that finishes deletes: it clears and removes the files
// and directories beneath each directory being deleted, then that directory,
// and then the files opts.Age covers. It reports whether another pass can do
// more. An item it can't clear or remove stays, as does each directory above
// it, and the pass goes on and returns those failures joined. Ending ctx ends
// the pass, and a later one goes on from there.
func (s *Service) Sweep(ctx context.Context, opts SweepOptions) (bool, error) {
	swept, err := s.blobs.Sweep(ctx, s.db, clearingStore{opts.ClearFile}, data.SweepOptions{
		Batch:          opts.Batch,
		StaleOlderThan: opts.Age,
		OnRemoveDirectory: func(ctx context.Context, _ *sqlate.Tx, directory blobfs.Directory) error {
			return opts.ClearDirectory(ctx, directory.ID)
		},
	})
	if err != nil {
		return swept.More, fmt.Errorf("tree: sweep: %w", err)
	}
	return swept.More, nil
}

func (p Placement) refused(err error) error {
	if errors.Is(err, query.ErrVersionMismatch) {
		return fmt.Errorf("%w: %v", ErrVersionMismatch, err)
	}
	deleting, ok := errors.AsType[*blobfs.DeletingError](err)
	if ok && (deleting.ID == p.ID || p.ParentID != nil && deleting.ID == *p.ParentID) {
		return fmt.Errorf("%w: %v", blobfs.ErrNotFound, err)
	}
	return err
}

// LockTree takes blobfs's tree lock until tx ends, so no directory is moved
// or marked for deletion meanwhile, and no other holder of the lock runs.
// blobfs's own moves take it before they change a row, so a transaction that
// also calls Hold takes this lock first.
func (s *Service) LockTree(ctx context.Context, tx *sqlate.Tx) error {
	return s.blobs.Directories.LockTree(ctx, tx)
}

// Level returns how many directories below the root the directory with
// directoryID is, read through session: 0 for the root. It stays true only
// while the session's transaction holds the tree lock. A missing directory is
// blobfs.ErrNotFound.
func (s *Service) Level(ctx context.Context, session sqlate.Session, directoryID string) (int, error) {
	level, err := s.store.level(ctx, session, directoryID)
	if err == nil && level < 0 {
		err = blobfs.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("tree: level of %s: %w", directoryID, err)
	}
	return int(level), nil
}

// Height returns how many levels of directories are beneath the directory with
// directoryID, read through session: 0 for one that holds no directory. It
// looks no more than most levels down, so it returns most for any height from
// there up. It stays true only while the session's transaction holds the tree
// lock. A missing directory is blobfs.ErrNotFound.
func (s *Service) Height(ctx context.Context, session sqlate.Session, directoryID string, most int) (int, error) {
	height, err := s.store.height(ctx, session, directoryID, most)
	if err == nil && height < 0 {
		err = blobfs.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("tree: height of %s: %w", directoryID, err)
	}
	return int(height), nil
}

// Hold keeps the directory with directoryID from being moved, renamed, or
// marked for deletion until session's transaction ends, so session must be
// one. It waits for a transaction that is doing so, then compares versions: a
// directory no longer at version is [ErrStale], and a missing one is
// blobfs.ErrNotFound. Holders of one directory don't wait on each other.
func (s *Service) Hold(ctx context.Context, session sqlate.Session, directoryID string, version int64) error {
	current, err := s.store.hold(ctx, session, directoryID)
	if err := unchanged(current, version, err); err != nil {
		return fmt.Errorf("tree: hold %s: %w", directoryID, err)
	}
	return nil
}

// HoldAtAnyVersion keeps the directory with directoryID as [Service.Hold] does,
// whatever its version. A missing directory is blobfs.ErrNotFound, and one that
// is being deleted is held.
func (s *Service) HoldAtAnyVersion(ctx context.Context, session sqlate.Session, directoryID string) error {
	_, err := s.store.hold(ctx, session, directoryID)
	if errors.Is(err, sql.ErrNoRows) {
		err = blobfs.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tree: hold %s: %w", directoryID, err)
	}
	return nil
}

// HoldFile keeps the file with fileID from being moved, renamed, or marked for
// deletion until session's transaction ends, as [Service.Hold] keeps a
// directory, and with its errors.
func (s *Service) HoldFile(ctx context.Context, session sqlate.Session, fileID string, version int64) error {
	current, err := s.store.holdFile(ctx, session, fileID)
	if err := unchanged(current, version, err); err != nil {
		return fmt.Errorf("tree: hold file %s: %w", fileID, err)
	}
	return nil
}

func unchanged(current, version int64, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return blobfs.ErrNotFound
	}
	if err == nil && current != version {
		return fmt.Errorf("%w: it was at %d and is at %d", ErrStale, version, current)
	}
	return err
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
