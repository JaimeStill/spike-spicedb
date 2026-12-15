package changes

import (
	"context"
	"errors"
	"fmt"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const (
	directory = "directory"
	file      = "file"
)

// MaxLevelLimit is the greatest level limit, and the default. SpiceDB answers
// every check at it, with room for ten nested groups. See docs/ontology.md
const MaxLevelLimit = 32

// Tree is the record of the tree in PostgreSQL that a change reads and
// writes, through the session it is given. A missing item is
// blobfs.ErrNotFound to Placement, FilePlacement, Level, and Hold.
type Tree interface {
	Placement(ctx context.Context, session sqlate.Session, directoryID string) (tree.Placement, error)
	FilePlacement(ctx context.Context, session sqlate.Session, fileID string) (tree.Placement, error)

	// LockTree keeps every directory where it is until tx ends. A change that
	// also calls Hold calls LockTree first, as a move takes its locks.
	LockTree(ctx context.Context, tx *sqlate.Tx) error

	// Level is how many directories below the root the directory is.
	Level(ctx context.Context, session sqlate.Session, directoryID string) (int, error)

	// Hold keeps the directory as it is until session's transaction ends, and
	// is tree.ErrStale when the directory is no longer at version.
	Hold(ctx context.Context, session sqlate.Session, directoryID string, version int64) error

	CreateDirectory(ctx context.Context, session sqlate.Session, parentID, name string) (blobfs.Directory, error)
	CreateFile(ctx context.Context, session sqlate.Session, directoryID, name, contentType string) (blobfs.File, error)
	Restrict(ctx context.Context, session sqlate.Session, directoryID string) error
	Unrestrict(ctx context.Context, session sqlate.Session, directoryID string) error
}

// Applier brings an item's relationships to what PostgreSQL's record
// requires, as go-access/postgres's does, and returns the write's token, or
// an empty one when there was nothing to write.
type Applier interface {
	Apply(ctx context.Context, change accesspg.Change) (string, error)
}

// Service runs the changes: each commits to the Tree with its event, then is
// applied.
type Service struct {
	db       sqlate.Beginner
	tree     Tree
	recorder *Recorder
	applier  Applier
	limit    int
}

// Options are a [Service]'s optional settings.
type Options struct {
	// LevelLimit is the deepest level a directory may be created at, counted
	// in directories below the root, from 1 to [MaxLevelLimit]. Zero is
	// MaxLevelLimit. Directories already deeper stay, and files add no level.
	LevelLimit int
}

// New returns the Service that begins its transactions on db, the database of
// both tree and the sink recorder writes through, and applies each change
// through applier, whose state function is [State] over the same tree. It
// panics when any is nil, or when the level limit is out of its range.
func New(db sqlate.Beginner, tree Tree, recorder *Recorder, applier Applier, opts Options) *Service {
	if db == nil {
		panic("changes: New requires a Beginner")
	}
	if tree == nil {
		panic("changes: New requires a Tree")
	}
	if recorder == nil {
		panic("changes: New requires a Recorder")
	}
	if applier == nil {
		panic("changes: New requires an Applier")
	}
	if opts.LevelLimit == 0 {
		opts.LevelLimit = MaxLevelLimit
	}
	if opts.LevelLimit < 1 || opts.LevelLimit > MaxLevelLimit {
		panic(fmt.Sprintf("changes: New requires an Options.LevelLimit from 1 to %d", MaxLevelLimit))
	}
	return &Service{db: db, tree: tree, recorder: recorder, applier: applier, limit: opts.LevelLimit}
}

// CreateDirectory creates the directory named name in the directory with
// parentID, and returns it with the token of its relationship write, as
// [Service.Restrict] does. The new directory inherits access, and no one is
// granted any on it.
//
// version is the parent's version as the caller read it, before it checked
// that the create is allowed, and guards the parent as [Service.Restrict]'s
// guards its directory. The create also holds the tree lock until it commits,
// so no move changes the parent's level meanwhile.
//
// A directory below the level limit is [ErrTooDeep], and a taken name
// blobfs.ErrNameTaken, or blobfs.ErrDeleting while the directory that holds
// it is being deleted. A name that blobfs refuses is blobfs.ErrInvalidName.
// No refusal leaves a directory or an event. With an error matching
// [ErrNotApplied] the created directory is returned too: it is recorded, and
// no one is allowed anything on it until it is applied.
func (s *Service) CreateDirectory(ctx context.Context, parentID string, version int64, name string) (blobfs.Directory, string, error) {
	var created blobfs.Directory
	token, err := s.commit(ctx, func(tx *sqlate.Tx) (accesspg.Change, error) {
		if err := s.tree.LockTree(ctx, tx); err != nil {
			return accesspg.Change{}, err
		}
		if err := s.tree.Hold(ctx, tx, parentID, version); err != nil {
			return accesspg.Change{}, err
		}
		above, err := s.tree.Level(ctx, tx, parentID)
		if err != nil {
			return accesspg.Change{}, err
		}
		if above+1 > s.limit {
			return accesspg.Change{}, fmt.Errorf("%w: level %d, and the limit is %d", ErrTooDeep, above+1, s.limit)
		}
		created, err = s.tree.CreateDirectory(ctx, tx, parentID, name)
		return accesspg.Change{Item: access.Resource{Type: directory, ID: created.ID}}, err
	})
	if err != nil {
		err = fmt.Errorf("changes: create directory in %s: %w", parentID, err)
	}
	if err != nil && !errors.Is(err, ErrNotApplied) {
		return blobfs.Directory{}, "", err
	}
	return created, token, err
}

// CreateFile creates the file named name, of the media type contentType and
// with no contents, in the directory with parentID, and returns it with the
// token of its relationship write. Its version and errors are
// [Service.CreateDirectory]'s, except that a file has no level, so the create
// takes no tree lock and is never ErrTooDeep.
func (s *Service) CreateFile(ctx context.Context, parentID string, version int64, name, contentType string) (blobfs.File, string, error) {
	var created blobfs.File
	token, err := s.commit(ctx, func(tx *sqlate.Tx) (accesspg.Change, error) {
		if err := s.tree.Hold(ctx, tx, parentID, version); err != nil {
			return accesspg.Change{}, err
		}
		var err error
		created, err = s.tree.CreateFile(ctx, tx, parentID, name, contentType)
		return accesspg.Change{Item: access.Resource{Type: file, ID: created.ID}}, err
	})
	if err != nil {
		err = fmt.Errorf("changes: create file in %s: %w", parentID, err)
	}
	if err != nil && !errors.Is(err, ErrNotApplied) {
		return blobfs.File{}, "", err
	}
	return created, token, err
}

// Restrict restricts the directory with id, so it uses its own grants alone,
// and returns the token of its relationship write, which access.AtLeast
// takes: a read at that token reflects this change or a later one. A
// directory already restricted is recorded and applied again.
//
// version is the directory's version as the caller read it, before it checked
// that the change is allowed. A directory moved, renamed, or marked for
// deletion since then is refused with tree.ErrStale, and none of those can
// happen between that comparison and the commit. Restricting a directory
// doesn't change its version.
//
// The root is refused with [ErrRoot] and a missing directory with
// blobfs.ErrNotFound. No refusal leaves an event. An error matching
// [ErrNotApplied] means the change is recorded and the readers above may
// still be allowed, and one matching [ErrUncertain] that it may be recorded.
func (s *Service) Restrict(ctx context.Context, id string, version int64) (string, error) {
	token, err := s.change(ctx, id, version, func(tx *sqlate.Tx, inherited access.Relationship) ([]access.Relationship, error) {
		return []access.Relationship{inherited}, s.tree.Restrict(ctx, tx, id)
	})
	if err != nil {
		return "", fmt.Errorf("changes: restrict %s: %w", id, err)
	}
	return token, nil
}

// Unrestrict lets the directory with id inherit again. Its version, token, and
// errors are [Service.Restrict]'s, except that after [ErrNotApplied] the
// readers above may still be refused. A directory deleted after the change
// commits and before it is applied has nothing to write, and so no token: it
// is blobfs.ErrNotFound, and its event stays.
func (s *Service) Unrestrict(ctx context.Context, id string, version int64) (string, error) {
	token, err := s.change(ctx, id, version, func(tx *sqlate.Tx, _ access.Relationship) ([]access.Relationship, error) {
		return nil, s.tree.Unrestrict(ctx, tx, id)
	})
	if err != nil {
		return "", fmt.Errorf("changes: unrestrict %s: %w", id, err)
	}
	return token, nil
}

type record func(tx *sqlate.Tx, inherited access.Relationship) (left []access.Relationship, err error)

func (s *Service) change(ctx context.Context, id string, version int64, record record) (string, error) {
	return s.commit(ctx, func(tx *sqlate.Tx) (accesspg.Change, error) {
		if err := s.tree.Hold(ctx, tx, id, version); err != nil {
			return accesspg.Change{}, err
		}
		placement, err := s.tree.Placement(ctx, tx, id)
		if err != nil {
			return accesspg.Change{}, err
		}
		if placement.ParentID == nil {
			return accesspg.Change{}, ErrRoot
		}
		item := access.Resource{Type: directory, ID: placement.ID}
		left, err := record(tx, link(item, "access_parent", *placement.ParentID))
		if err != nil {
			return accesspg.Change{}, err
		}
		return accesspg.Change{Item: item, Left: left}, nil
	})
}

func (s *Service) commit(ctx context.Context, run func(tx *sqlate.Tx) (accesspg.Change, error)) (string, error) {
	emit := s.recorder.Emit(ctx, func(tx *sqlate.Tx, q *event.Queue) (accesspg.Change, error) {
		change, err := run(tx)
		if err != nil {
			return accesspg.Change{}, err
		}
		raiseChanged(q, change)
		return change, nil
	})
	emitted := false
	committed, err := sqlate.Transact(ctx, s.db, func(tx *sqlate.Tx) (accesspg.Change, error) {
		change, err := emit(tx)
		emitted = err == nil
		return change, err
	}, nil)
	if err != nil && emitted {
		return "", fmt.Errorf("%w: %w", ErrUncertain, err)
	}
	if err != nil {
		return "", err
	}
	token, err := s.applier.Apply(ctx, committed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotApplied, err)
	}
	if token == "" {
		return "", fmt.Errorf("deleted before it was applied: %w", blobfs.ErrNotFound)
	}
	return token, nil
}

// State returns the state function go-access/postgres's Applier reads an
// item's record in records with. An inheriting directory must have parent and
// access_parent to the directory above it; a restricted one must have parent
// and must not have access_parent. A file must have parent alone. The root,
// and an item that no longer exists, require nothing. An item of another type
// is an error, so a relay would hold every later event behind that item's;
// only directories and files may be recorded. A nil records panics.
func State(records Tree) accesspg.State {
	if records == nil {
		panic("changes: State requires a Tree")
	}
	return func(ctx context.Context, session sqlate.Session, item access.Resource) ([]access.Update, error) {
		var placement tree.Placement
		var err error
		switch item.Type {
		case directory:
			placement, err = records.Placement(ctx, session, item.ID)
		case file:
			placement, err = records.FilePlacement(ctx, session, item.ID)
		default:
			return nil, fmt.Errorf("changes: no state for an item of type %q", item.Type)
		}
		if errors.Is(err, blobfs.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if placement.ParentID == nil {
			return nil, nil
		}
		required := []access.Update{{Operation: access.Touch, Relationship: link(item, "parent", *placement.ParentID)}}
		if item.Type == file {
			return required, nil
		}
		inherit := access.Touch
		if placement.Restricted {
			inherit = access.Delete
		}
		return append(required, access.Update{Operation: inherit, Relationship: link(item, "access_parent", *placement.ParentID)}), nil
	}
}

func link(item access.Resource, relation, parentID string) access.Relationship {
	return access.Relationship{
		Resource: item,
		Relation: relation,
		Subject:  access.Subject{Type: directory, ID: parentID},
	}
}
