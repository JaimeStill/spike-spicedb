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

const directory = "directory"

// Tree is the record of the tree in PostgreSQL that a change reads and
// writes, through the session it is given. A missing directory is
// blobfs.ErrNotFound to Placement and to Hold.
type Tree interface {
	Placement(ctx context.Context, session sqlate.Session, directoryID string) (tree.Placement, error)

	// Hold keeps the directory as it is until session's transaction ends, and
	// is tree.ErrStale when the directory is no longer at version.
	Hold(ctx context.Context, session sqlate.Session, directoryID string, version int64) error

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
}

// New returns the Service that begins its transactions on db, the database of
// both tree and the sink recorder writes through, and applies each change
// through applier, whose state function is [State] over the same tree. It
// panics when any is nil.
func New(db sqlate.Beginner, tree Tree, recorder *Recorder, applier Applier) *Service {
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
	return &Service{db: db, tree: tree, recorder: recorder, applier: applier}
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
	emit := s.recorder.Emit(ctx, func(tx *sqlate.Tx, q *event.Queue) (accesspg.Change, error) {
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
		change := accesspg.Change{Item: item, Left: left}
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

// State returns the state function go-access/postgres's Applier reads a
// directory's record in records with. An inheriting directory must have
// parent and access_parent to the directory above it; a restricted one must
// have parent and must not have access_parent. The root, and a directory that
// no longer exists, require nothing. An item of another type is an error, so
// a relay would hold every later event behind that item's; only directories
// may be recorded. A nil records panics.
func State(records Tree) accesspg.State {
	if records == nil {
		panic("changes: State requires a Tree")
	}
	return func(ctx context.Context, session sqlate.Session, item access.Resource) ([]access.Update, error) {
		if item.Type != directory {
			return nil, fmt.Errorf("changes: no state for an item of type %q", item.Type)
		}
		placement, err := records.Placement(ctx, session, item.ID)
		if errors.Is(err, blobfs.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if placement.ParentID == nil {
			return nil, nil
		}
		inherit := access.Touch
		if placement.Restricted {
			inherit = access.Delete
		}
		return []access.Update{
			{Operation: access.Touch, Relationship: link(item, "parent", *placement.ParentID)},
			{Operation: inherit, Relationship: link(item, "access_parent", *placement.ParentID)},
		}, nil
	}
}

func link(item access.Resource, relation, parentID string) access.Relationship {
	return access.Relationship{
		Resource: item,
		Relation: relation,
		Subject:  access.Subject{Type: directory, ID: parentID},
	}
}
