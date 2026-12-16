package changes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

const (
	directory = "directory"
	file      = "file"
	group     = "group"
)

// MaxLevelLimit is the greatest level limit, and the default. SpiceDB answers
// every check at it, with room for ten nested groups. See docs/ontology.md
const MaxLevelLimit = 32

// Tree is the record of the tree in PostgreSQL that a change reads and
// writes, through the session it is given. A missing item is blobfs.ErrNotFound
// to Placement, FilePlacement, Level, Height, Hold, HoldAtAnyVersion, HoldFile,
// DeleteFile, and DeleteDirectory.
type Tree interface {
	Placement(ctx context.Context, session sqlate.Session, directoryID string) (tree.Placement, error)
	FilePlacement(ctx context.Context, session sqlate.Session, fileID string) (tree.Placement, error)

	// LockTree keeps every directory where it is until tx ends. A change that
	// also calls Hold calls LockTree first, as a move takes its locks.
	LockTree(ctx context.Context, tx *sqlate.Tx) error

	// Level is how many directories below the root the directory is.
	Level(ctx context.Context, session sqlate.Session, directoryID string) (int, error)

	// Height is how many levels of directories are beneath the directory, or
	// most when there are more.
	Height(ctx context.Context, session sqlate.Session, directoryID string, most int) (int, error)

	// Hold keeps the directory as it is until session's transaction ends, and
	// is tree.ErrStale when the directory is no longer at version.
	Hold(ctx context.Context, session sqlate.Session, directoryID string, version int64) error

	// HoldAtAnyVersion is Hold with no version to compare.
	HoldAtAnyVersion(ctx context.Context, session sqlate.Session, directoryID string) error

	// HoldFile is Hold for a file.
	HoldFile(ctx context.Context, session sqlate.Session, fileID string, version int64) error

	CreateDirectory(ctx context.Context, session sqlate.Session, parentID, name string) (blobfs.Directory, error)
	CreateFile(ctx context.Context, session sqlate.Session, directoryID, name, contentType string) (blobfs.File, error)

	// MoveDirectory and MoveFile move the item placed at from, with what it
	// holds, and are tree.ErrVersionMismatch when it is no longer at from's
	// version.
	MoveDirectory(ctx context.Context, tx *sqlate.Tx, from tree.Placement, parentID, name string) (blobfs.Directory, error)
	MoveFile(ctx context.Context, session sqlate.Session, from tree.Placement, directoryID, name string) (blobfs.File, error)

	// DeleteFile marks the file as being deleted, so nothing serves it from
	// tx's commit, and is tree.ErrVersionMismatch when it is no longer at
	// version. PurgeFile then removes its row.
	DeleteFile(ctx context.Context, tx *sqlate.Tx, fileID string, version int64) error
	PurgeFile(ctx context.Context, session sqlate.Session, fileID string) error

	// DeleteDirectory is DeleteFile for a directory and all it holds. It takes
	// the lock of LockTree, so no other lock in tx comes before it, and is
	// blobfs.ErrRootDirectory for the root.
	DeleteDirectory(ctx context.Context, tx *sqlate.Tx, directoryID string, version int64) error

	Restrict(ctx context.Context, session sqlate.Session, directoryID string) error
	Unrestrict(ctx context.Context, session sqlate.Session, directoryID string) error
}

// Groups is the record in PostgreSQL of which groups exist and which are inside
// which, which package groups keeps, through the session it is given. A missing
// group is groups.ErrNotFound to Rename, Find, Hold, and Delete, and a name
// another group has groups.ErrNameTaken to Create and Rename.
type Groups interface {
	Create(ctx context.Context, session sqlate.Session, name string) (groups.Group, error)
	Rename(ctx context.Context, session sqlate.Session, groupID, name string) error
	Find(ctx context.Context, session sqlate.Session, groupID string) (groups.Group, error)

	// Hold keeps the group from being deleted or renamed until session's
	// transaction ends.
	Hold(ctx context.Context, session sqlate.Session, groupID string) error

	// LockNesting makes changes to which groups are nested run one at a time
	// until tx ends. A change that also calls Hold or Delete calls LockNesting
	// first.
	LockNesting(ctx context.Context, tx *sqlate.Tx) error

	// Nest records the member, a group, as directly inside the group. It is
	// groups.ErrCycle when a group would be inside itself, and
	// groups.ErrChainTooLong when a chain would pass groups.MaxChain. Its answer
	// needs the lock of LockNesting, and both groups held.
	Nest(ctx context.Context, session sqlate.Session, groupID, memberID string) error

	// Unnest removes that record, if there is one, under the lock of
	// LockNesting.
	Unnest(ctx context.Context, session sqlate.Session, groupID, memberID string) error

	// Nested reports whether the member, a group, is directly inside the group.
	Nested(ctx context.Context, session sqlate.Session, groupID, memberID string) (bool, error)

	// Delete removes the group and every nesting it is part of, under the lock of
	// LockNesting, and keeps that its cleanup is due. It waits for each
	// transaction that holds the group.
	Delete(ctx context.Context, session sqlate.Session, groupID string) error
}

// Grants is the log of changes to grants and memberships in PostgreSQL, which
// package sharing keeps, through the session it is given.
type Grants interface {
	// LockOwners makes changes to the root's grants run one at a time until tx
	// ends. A change takes it after Hold.
	LockOwners(ctx context.Context, tx *sqlate.Tx) error

	// KeepOwner is sharing.ErrLastOwner when e would leave the root with no
	// user as its owner. Its answer needs the lock of LockOwners.
	KeepOwner(ctx context.Context, session sqlate.Session, e sharing.Entry) error

	// Record adds e to the log.
	Record(ctx context.Context, session sqlate.Session, e sharing.Entry) error

	// Required is what the log requires between item and holder.
	Required(ctx context.Context, session sqlate.Session, item access.Resource, holder access.Subject) ([]access.Update, error)
}

// Applier brings an item's relationships to what PostgreSQL's record
// requires, as go-access/postgres's does, and returns the write's token, or
// an empty one when there was nothing to write. Clear removes every
// relationship of an item whose record is gone, and no apply of the item
// overlaps it.
type Applier interface {
	Apply(ctx context.Context, change accesspg.Change) (string, error)
	Clear(ctx context.Context, item access.Resource) (string, error)
}

// DB begins the changes' transactions, and runs what follows one's commit, as
// a *sqlate.DB does.
type DB interface {
	sqlate.Beginner
	sqlate.Session
}

// Service runs the changes: each commits to the Tree or to the Grants with its
// event, then is applied. A rename and a group's creation change no
// relationship, so they have no event and nothing to apply. A delete has no
// event either. A file's and a group's are then cleared, and a directory's is
// left to the sweeper.
type Service struct {
	db       DB
	tree     Tree
	groups   Groups
	grants   Grants
	recorder *Recorder
	applier  Applier
	limit    int
}

// Dependencies is what a [Service] is built from. Every field is required.
type Dependencies struct {
	// DB is the database of Tree, of Groups, of Grants, and of the sink
	// Recorder writes through.
	DB DB

	// Tree is the record of the tree.
	Tree Tree

	// Groups is the record of which groups exist and which are nested.
	Groups Groups

	// Grants is the log of changes to grants and memberships.
	Grants Grants

	// Recorder emits each change's event.
	Recorder *Recorder

	// Applier applies each change. Its state function is [State] over the same
	// Tree, Groups, and Grants.
	Applier Applier
}

// Options are a [Service]'s optional settings.
type Options struct {
	// LevelLimit is the deepest level a directory may be created at or moved
	// to, counted in directories below the root, from 1 to [MaxLevelLimit].
	// Zero is MaxLevelLimit. Directories already deeper stay, and files add no
	// level.
	LevelLimit int
}

// New returns the Service over d. It panics when a field is nil, and names it,
// or when the level limit is out of its range.
func New(d Dependencies, opts Options) *Service {
	switch {
	case d.DB == nil:
		panic("changes: New requires a DB")
	case d.Tree == nil:
		panic("changes: New requires a Tree")
	case d.Groups == nil:
		panic("changes: New requires Groups")
	case d.Grants == nil:
		panic("changes: New requires Grants")
	case d.Recorder == nil:
		panic("changes: New requires a Recorder")
	case d.Applier == nil:
		panic("changes: New requires an Applier")
	}
	if opts.LevelLimit == 0 {
		opts.LevelLimit = MaxLevelLimit
	}
	if opts.LevelLimit < 1 || opts.LevelLimit > MaxLevelLimit {
		panic(fmt.Sprintf("changes: New requires an Options.LevelLimit from 1 to %d", MaxLevelLimit))
	}
	return &Service{db: d.DB, tree: d.Tree, groups: d.Groups, grants: d.Grants, recorder: d.Recorder, applier: d.Applier, limit: opts.LevelLimit}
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

// Rename gives item, a directory or a file, the name in the directory it is
// in, and returns its new version. No relationship changes, so a rename
// records no event and writes nothing to SpiceDB.
//
// version is the item's version as the caller knows it. An item moved,
// renamed, or marked for deletion since is refused with
// tree.ErrVersionMismatch, and none of those can happen between that
// comparison and the commit. The root is [ErrRoot], and a missing item
// blobfs.ErrNotFound. A taken name and a name blobfs refuses are
// [Service.CreateDirectory]'s errors. No refusal renames the item. One matching
// [ErrUncertain] means that it may be renamed.
//
// A file's rename holds the file's directory before it changes the file, so it
// and a delete of that directory, or of one above it, never wait for each other.
func (s *Service) Rename(ctx context.Context, item access.Resource, version int64, name string) (int64, error) {
	renamed, err := transact(ctx, s.db, func(tx *sqlate.Tx) (int64, error) {
		from, err := s.locate(ctx, tx, item, version)
		if err != nil {
			return 0, err
		}
		if item.Type == file {
			if err := s.tree.HoldAtAnyVersion(ctx, tx, *from.ParentID); err != nil {
				return 0, err
			}
		}
		return s.relocate(ctx, tx, item.Type, from, place{*from.ParentID, name})
	})
	if err != nil {
		return 0, fmt.Errorf("changes: rename %s %s: %w", item.Type, item.ID, err)
	}
	return renamed, nil
}

// Move moves item, a directory or a file, into the directory with parentID
// under the name it has, and returns its new version and the token of its
// relationship write, as [Service.Restrict] does. What a directory holds moves
// with it, and a restricted one stays restricted. The event names the links to
// the directory it left.
//
// version is the item's, and it, the root, and a taken name are refused as
// [Service.Rename] refuses them. parentVersion is the new parent's version as
// the caller read it, before it checked that the move is allowed, and guards
// the parent as [Service.CreateDirectory]'s does.
//
// The directory the item is already in is [ErrAlreadyThere], a directory moved
// into itself or beneath itself blobfs.ErrCycle, and a directory that would
// put itself or any beneath it below the level limit [ErrTooDeep]. A
// directory's move holds the tree lock until it commits, so no other move or
// create changes the levels it measured. No refusal leaves an event. An error
// matching [ErrNotApplied] means the move is recorded and access may be as it
// was, and one matching [ErrUncertain] that it may be recorded.
func (s *Service) Move(ctx context.Context, item access.Resource, version int64, parentID string, parentVersion int64) (int64, string, error) {
	var moved int64
	token, err := s.commit(ctx, func(tx *sqlate.Tx) (accesspg.Change, error) {
		from, err := s.locate(ctx, tx, item, version)
		if err != nil {
			return accesspg.Change{}, err
		}
		if *from.ParentID == parentID {
			return accesspg.Change{}, ErrAlreadyThere
		}
		if err := s.tree.Hold(ctx, tx, parentID, parentVersion); err != nil {
			return accesspg.Change{}, err
		}
		if moved, err = s.relocate(ctx, tx, item.Type, from, place{parentID, from.Name}); err != nil {
			return accesspg.Change{}, err
		}
		recorded := access.Resource{Type: item.Type, ID: from.ID}
		left := []access.Relationship{link(recorded, "parent", *from.ParentID)}
		if item.Type == directory {
			left = append(left, link(recorded, "access_parent", *from.ParentID))
			err = s.withinLimit(ctx, tx, from.ID)
		}
		return accesspg.Change{Item: recorded, Left: left}, err
	})
	if err != nil {
		return 0, "", fmt.Errorf("changes: move %s %s into %s: %w", item.Type, item.ID, parentID, err)
	}
	return moved, token, nil
}

// DeleteFile deletes the file with id. From the commit it is gone: nothing
// serves it, and [State] requires nothing of it. The delete then removes every
// relationship that names the file, after any apply of it that is already
// running, and removes its row, which frees its name.
//
// version is the file's version as the caller knows it. A file moved, renamed,
// or changed since is tree.ErrVersionMismatch, and one that is missing or
// already being deleted blobfs.ErrNotFound. Neither deletes it. One matching
// [ErrUncertain] means that it may be deleted, and one matching
// [ErrNotCleared] that it is.
//
// A delete records no event and no entry in the log, and leaves those the file
// has. What finishes it is the file's own row, which the sweeper finds.
func (s *Service) DeleteFile(ctx context.Context, id string, version int64) error {
	_, err := transact(ctx, s.db, func(tx *sqlate.Tx) (struct{}, error) {
		return struct{}{}, s.tree.DeleteFile(ctx, tx, id, version)
	})
	if err != nil {
		return fmt.Errorf("changes: delete file %s: %w", id, err)
	}
	if _, err = s.applier.Clear(ctx, access.Resource{Type: file, ID: id}); err == nil {
		err = s.tree.PurgeFile(ctx, s.db, id)
	}
	if err != nil {
		return fmt.Errorf("changes: delete file %s: %w: %w", id, ErrNotCleared, err)
	}
	return nil
}

// DeleteDirectory deletes the directory with id and every directory and file
// beneath it, restricted ones included. From the commit all of them are gone, as
// a file is after [Service.DeleteFile]. The delete clears nothing itself: the
// caller wakes the sweeper, which clears and removes what the directory held,
// and then the directory, whose name is taken until then.
//
// A create in any of those directories, and a move into one, either commits
// first, and the new item is deleted with the rest, or is refused.
//
// version is the directory's version as the caller knows it. The root is
// [ErrRoot], and the other refusals are [Service.DeleteFile]'s. None of them
// deletes anything. One matching [ErrUncertain] means that the directory may be
// deleted. A delete records no event and no entry in the log.
func (s *Service) DeleteDirectory(ctx context.Context, id string, version int64) error {
	_, err := transact(ctx, s.db, func(tx *sqlate.Tx) (struct{}, error) {
		err := s.tree.DeleteDirectory(ctx, tx, id, version)
		if errors.Is(err, blobfs.ErrRootDirectory) {
			err = ErrRoot
		}
		return struct{}{}, err
	})
	if err != nil {
		return fmt.Errorf("changes: delete directory %s: %w", id, err)
	}
	return nil
}

func (s *Service) locate(ctx context.Context, tx *sqlate.Tx, item access.Resource, version int64) (tree.Placement, error) {
	if item.Type == directory {
		if err := s.tree.LockTree(ctx, tx); err != nil {
			return tree.Placement{}, err
		}
	}
	from, err := placementOf(ctx, s.tree, tx, item)
	if err != nil {
		return tree.Placement{}, err
	}
	if from.ParentID == nil {
		return tree.Placement{}, ErrRoot
	}
	if from.Version != version {
		return tree.Placement{}, fmt.Errorf("%w: %d given, and it is at %d", tree.ErrVersionMismatch, version, from.Version)
	}
	return from, nil
}

type place struct {
	parentID, name string
}

func (s *Service) relocate(ctx context.Context, tx *sqlate.Tx, itemType string, from tree.Placement, to place) (int64, error) {
	if itemType == file {
		moved, err := s.tree.MoveFile(ctx, tx, from, to.parentID, to.name)
		return moved.Version, err
	}
	moved, err := s.tree.MoveDirectory(ctx, tx, from, to.parentID, to.name)
	return moved.Version, err
}

func (s *Service) withinLimit(ctx context.Context, tx *sqlate.Tx, directoryID string) error {
	level, err := s.tree.Level(ctx, tx, directoryID)
	if err != nil {
		return err
	}
	height, err := s.tree.Height(ctx, tx, directoryID, s.limit)
	if err != nil {
		return err
	}
	if level+height > s.limit {
		return fmt.Errorf("%w: level %d or deeper, and the limit is %d", ErrTooDeep, level+height, s.limit)
	}
	return nil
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

// ChangeGrant gives e.Holder the role e names on the item e.On, in place of any
// other it has there, or revokes its access there when e names none, and
// returns the token of its relationship write, as [Service.Restrict] does. It
// records e in the log with the event, which names the item and the holder. A
// change already made is recorded and applied again.
//
// version is the item's version as the caller read it, before it checked that
// the change is allowed, and guards the item, a directory or a file, as
// [Service.Restrict]'s guards its directory. A change on the root also waits
// for every other one there to commit, and is sharing.ErrLastOwner when it
// would leave the root with no user as its owner.
//
// A role given to a group that the Groups don't hold is groups.ErrNotFound, and
// the group can't be deleted before the commit. A revoke doesn't look for the
// group, so one from an imported group works. A missing item is
// blobfs.ErrNotFound. No refusal leaves an entry or an event.
// An error matching [ErrNotApplied] means the change is recorded and the holder
// may still have what it had, and one matching [ErrUncertain] that it may be
// recorded. An item deleted before the apply is [Service.Unrestrict]'s case.
func (s *Service) ChangeGrant(ctx context.Context, e sharing.Entry, version int64) (string, error) {
	token, err := s.commit(ctx, func(tx *sqlate.Tx) (accesspg.Change, error) {
		if err := s.hold(ctx, tx, e.On, version); err != nil {
			return accesspg.Change{}, err
		}
		if e.Holder.Type == group && e.Role != sharing.NoRole {
			if err := s.groups.Hold(ctx, tx, e.Holder.ID); err != nil {
				return accesspg.Change{}, err
			}
		}
		if e.On.ID == blobfs.RootID {
			if err := s.grants.LockOwners(ctx, tx); err != nil {
				return accesspg.Change{}, err
			}
			if err := s.grants.KeepOwner(ctx, tx, e); err != nil {
				return accesspg.Change{}, err
			}
		}
		return accesspg.Change{Item: e.On, Subject: e.Holder}, s.grants.Record(ctx, tx, e)
	})
	if err != nil {
		return "", fmt.Errorf("changes: change the grant of %s %s on %s %s: %w", e.Holder.Type, e.Holder.ID, e.On.Type, e.On.ID, err)
	}
	return token, nil
}

// CreateGroup records a group named name and returns it. The group has no
// members and no grants, so it records no event and writes nothing to SpiceDB.
//
// A name another group has is groups.ErrNameTaken, and leaves no group. An
// error matching [ErrUncertain] means that the group may be recorded. The name
// is one groups.ValidateName takes.
func (s *Service) CreateGroup(ctx context.Context, name string) (groups.Group, error) {
	created, err := transact(ctx, s.db, func(tx *sqlate.Tx) (groups.Group, error) {
		return s.groups.Create(ctx, tx, name)
	})
	if err != nil {
		return groups.Group{}, fmt.Errorf("changes: create group: %w", err)
	}
	return created, nil
}

// RenameGroup gives the group with id the name. Its members and grants stay, so
// it records no event and writes nothing to SpiceDB. A missing group is
// groups.ErrNotFound, and a name is refused as [Service.CreateGroup] refuses
// it.
func (s *Service) RenameGroup(ctx context.Context, id, name string) error {
	_, err := transact(ctx, s.db, func(tx *sqlate.Tx) (struct{}, error) {
		return struct{}{}, s.groups.Rename(ctx, tx, id, name)
	})
	if err != nil {
		return fmt.Errorf("changes: rename group %s: %w", id, err)
	}
	return nil
}

// ChangeMember puts e.Holder in the group e.On when e's role is
// sharing.RoleMember, or takes it out when e names none, and returns the token
// of its relationship write, as [Service.Restrict] does. It records e in the
// log with the event, which names the group and the member. A change already
// made is recorded and applied again.
//
// A group that the Groups don't hold is groups.ErrNotFound, and the group can't
// be deleted before the commit. One deleted after the commit and before the
// apply is groups.ErrNotFound too, and its event stays. When e.Holder is a
// group, the Groups record the link too, and the two groups must exist when one
// is added to the other. Adding is then groups.ErrCycle when a group would be
// inside itself, and groups.ErrChainTooLong when a chain of nested groups would
// be too long.
//
// Changes to nested groups run one at a time until each commits, so no two pass
// either limit together, and the last to commit has the log's newest entry. A
// removal doesn't look for the member, so it can take out an imported group.
//
// No refusal leaves an entry or an event. An error matching [ErrNotApplied]
// means the change is recorded and the member may still have what it had, and
// one matching [ErrUncertain] that it may be recorded. Until a group's removal
// is applied, SpiceDB can hold its link beside those added since. See
// docs/ontology.md
func (s *Service) ChangeMember(ctx context.Context, e sharing.Entry) (string, error) {
	token, err := s.commit(ctx, func(tx *sqlate.Tx) (accesspg.Change, error) {
		if err := s.placeMember(ctx, tx, e); err != nil {
			return accesspg.Change{}, err
		}
		return accesspg.Change{Item: e.On, Subject: e.Holder}, s.grants.Record(ctx, tx, e)
	})
	if err != nil {
		return "", fmt.Errorf("changes: change the membership of %s %s in %s: %w", e.Holder.Type, e.Holder.ID, e.On.ID, err)
	}
	return token, nil
}

// DeleteGroup deletes the group with id, with its members still in it. From the
// commit it is gone, with every nesting it was part of: its name is free, it can
// be granted nothing and put in no group, and [State] restores nothing of it.
// The delete then removes every relationship that names the group, those the
// service never made included. Until it has, the group's members keep what the
// group was granted.
//
// The commit waits for each change and each apply that names the group and has
// begun, so the clearing removes what they wrote. Changes to nested groups wait
// for the commit, as [Service.ChangeMember]'s do for each other.
//
// A missing group is groups.ErrNotFound, and one matching [ErrUncertain] may be
// deleted. An error matching [ErrNotApplied] means that the group is deleted and
// that relationships naming it may remain. The sweeper removes them from the
// record Groups keeps, and the relay has nothing to apply: a delete records no
// event and no entry in the log, and leaves those that name the group.
func (s *Service) DeleteGroup(ctx context.Context, id string) error {
	_, err := transact(ctx, s.db, func(tx *sqlate.Tx) (struct{}, error) {
		if err := s.groups.LockNesting(ctx, tx); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, s.groups.Delete(ctx, tx, id)
	})
	if err != nil {
		return fmt.Errorf("changes: delete group %s: %w", id, err)
	}
	if _, err := s.applier.Clear(ctx, sharing.GroupResource(id)); err != nil {
		return fmt.Errorf("changes: delete group %s: %w: %w", id, ErrNotApplied, err)
	}
	return nil
}

func (s *Service) placeMember(ctx context.Context, tx *sqlate.Tx, e sharing.Entry) error {
	if e.Holder.Type != group {
		return s.groups.Hold(ctx, tx, e.On.ID)
	}
	if err := s.groups.LockNesting(ctx, tx); err != nil {
		return err
	}
	if err := s.groups.Hold(ctx, tx, e.On.ID); err != nil {
		return err
	}
	if e.Role == sharing.NoRole {
		return s.groups.Unnest(ctx, tx, e.On.ID, e.Holder.ID)
	}
	if err := s.groups.Hold(ctx, tx, e.Holder.ID); err != nil {
		return err
	}
	return s.groups.Nest(ctx, tx, e.On.ID, e.Holder.ID)
}

func (s *Service) hold(ctx context.Context, tx *sqlate.Tx, item access.Resource, version int64) error {
	if item.Type == file {
		return s.tree.HoldFile(ctx, tx, item.ID, version)
	}
	return s.tree.Hold(ctx, tx, item.ID, version)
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
	committed, err := transact(ctx, s.db, emit)
	if err != nil {
		return "", err
	}
	token, err := s.applier.Apply(ctx, committed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotApplied, err)
	}
	if token == "" {
		missing := blobfs.ErrNotFound
		if committed.Item.Type == group {
			missing = groups.ErrNotFound
		}
		return "", fmt.Errorf("deleted before it was applied: %w", missing)
	}
	return token, nil
}

func transact[T any](ctx context.Context, db sqlate.Beginner, run func(tx *sqlate.Tx) (T, error)) (T, error) {
	ran := false
	result, err := sqlate.Transact(ctx, db, func(tx *sqlate.Tx) (T, error) {
		result, err := run(tx)
		ran = err == nil
		return result, err
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil && ran {
		err = fmt.Errorf("%w: %w", ErrUncertain, err)
	}
	return result, err
}

// State returns the state function go-access/postgres's Applier reads an
// item's record in records, known, and grants with.
//
// With no subject it requires the item's links alone, and never a grant, so a
// move or a restrict writes no more on an item with many grants. An inheriting
// directory must have parent and access_parent to the directory above it; a
// restricted one must have parent and must not have access_parent. A file must
// have parent alone. The root requires nothing, and neither does an item that
// is being deleted or no longer exists.
//
// With a subject it requires what grants does between the item and that holder,
// and nothing once the item is being deleted or no longer exists. So no apply
// that begins after an item's delete commits writes a relationship of it.
//
// When the holder is a group, State first holds it in known, so the group can't
// be deleted until the apply's transaction ends, after its write. Once the group
// is deleted, State requires that each role grants names be gone, whatever the
// newest entry gave. A group known never held has no entry that gave it a role,
// and one with no entry at all keeps what it has.
//
// A group has no links, so with no subject it requires nothing. With one it
// requires what grants does between the group and that member, a user. When the
// member is a group, known decides instead: State holds the member as it does a
// holder, and the membership must be there when the one is recorded inside the
// other, and otherwise must not. Either way it requires nothing once the group no
// longer exists.
//
// An item of another type is an error, so a relay would hold every later event
// behind that item's; only directories, files, and groups may be recorded. A
// nil argument panics.
func State(records Tree, known Groups, grants Grants) accesspg.State {
	if records == nil {
		panic("changes: State requires a Tree")
	}
	if known == nil {
		panic("changes: State requires Groups")
	}
	if grants == nil {
		panic("changes: State requires Grants")
	}
	return func(ctx context.Context, session sqlate.Session, item access.Resource, holder access.Subject) ([]access.Update, error) {
		if item.Type == group {
			_, err := known.Find(ctx, session, item.ID)
			if errors.Is(err, groups.ErrNotFound) || err == nil && holder == (access.Subject{}) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			if holder.Type == group {
				return nesting(ctx, session, known, item, holder)
			}
			return grants.Required(ctx, session, item, holder)
		}
		placement, err := placementOf(ctx, records, session, item)
		if errors.Is(err, blobfs.ErrNotFound) || err == nil && placement.Deleting {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if holder != (access.Subject{}) {
			exists := true
			if holder.Type == group {
				if exists, err = holdIfKnown(ctx, session, known, holder.ID); err != nil {
					return nil, err
				}
			}
			required, err := grants.Required(ctx, session, item, holder)
			if !exists {
				required = withdrawn(required)
			}
			return required, err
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

func withdrawn(required []access.Update) []access.Update {
	deletes := slices.Clone(required)
	for i := range deletes {
		deletes[i].Operation = access.Delete
	}
	return deletes
}

func holdIfKnown(ctx context.Context, session sqlate.Session, known Groups, groupID string) (exists bool, err error) {
	err = known.Hold(ctx, session, groupID)
	if errors.Is(err, groups.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func nesting(ctx context.Context, session sqlate.Session, known Groups, item access.Resource, member access.Subject) ([]access.Update, error) {
	if _, err := holdIfKnown(ctx, session, known, member.ID); err != nil {
		return nil, err
	}
	nested, err := known.Nested(ctx, session, item.ID, member.ID)
	if err != nil {
		return nil, err
	}
	operation := access.Delete
	if nested {
		operation = access.Touch
	}
	return []access.Update{{Operation: operation, Relationship: access.Relationship{
		Resource: item, Relation: string(sharing.RoleMember), Subject: member,
	}}}, nil
}

func placementOf(ctx context.Context, records Tree, session sqlate.Session, item access.Resource) (tree.Placement, error) {
	switch item.Type {
	case directory:
		return records.Placement(ctx, session, item.ID)
	case file:
		return records.FilePlacement(ctx, session, item.ID)
	}
	return tree.Placement{}, fmt.Errorf("changes: an item of type %q is not a directory, a file, or a group", item.Type)
}

func link(item access.Resource, relation, parentID string) access.Relationship {
	return access.Relationship{
		Resource: item,
		Relation: relation,
		Subject:  access.Subject{Type: directory, ID: parentID},
	}
}
