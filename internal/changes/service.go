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

var changed = event.Define[accesspg.Change]("spike.directory.changed")

// Tree is the record of the tree in PostgreSQL that a change reads and
// writes, through the session it is given. A missing directory's Placement
// is blobfs.ErrNotFound.
type Tree interface {
	Placement(ctx context.Context, session sqlate.Session, directoryID string) (tree.Placement, error)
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
	recorder *event.Recorder[*sqlate.Tx]
	applier  Applier
}

// New returns the Service that begins its transactions on db, the database of
// both tree and the sink recorder writes through, and applies each change
// through applier, whose state function is [State] over the same tree. It
// panics when any is nil.
func New(db sqlate.Beginner, tree Tree, recorder *event.Recorder[*sqlate.Tx], applier Applier) *Service {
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
// The root is refused with [ErrRoot] and a missing directory with
// blobfs.ErrNotFound, and neither leaves an event. An error matching
// [ErrNotApplied] means the change is recorded and the readers above may
// still be allowed.
func (s *Service) Restrict(ctx context.Context, id string) (string, error) {
	token, err := s.change(ctx, id, func(tx *sqlate.Tx, inherited access.Relationship) ([]access.Relationship, error) {
		return []access.Relationship{inherited}, s.tree.Restrict(ctx, tx, id)
	})
	if err != nil {
		return "", fmt.Errorf("changes: restrict %s: %w", id, err)
	}
	return token, nil
}

// Unrestrict lets the directory with id inherit again. Its token and its
// errors are [Service.Restrict]'s, except that after [ErrNotApplied] the
// readers above may still be refused. A directory deleted after the change
// commits and before it is applied has nothing to write, and so no token: it
// is blobfs.ErrNotFound, and its event stays.
func (s *Service) Unrestrict(ctx context.Context, id string) (string, error) {
	token, err := s.change(ctx, id, func(tx *sqlate.Tx, _ access.Relationship) ([]access.Relationship, error) {
		return nil, s.tree.Unrestrict(ctx, tx, id)
	})
	if err != nil {
		return "", fmt.Errorf("changes: unrestrict %s: %w", id, err)
	}
	return token, nil
}

type record func(tx *sqlate.Tx, inherited access.Relationship) (left []access.Relationship, err error)

func (s *Service) change(ctx context.Context, id string, record record) (string, error) {
	committed, err := sqlate.Transact(ctx, s.db, s.recorder.Emit(ctx, func(tx *sqlate.Tx, q *event.Queue) (accesspg.Change, error) {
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
		changed.Raise(q, item.ID, change, event.RaiseOptions{})
		return change, nil
	}), nil)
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
