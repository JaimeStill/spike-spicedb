package items

import (
	"context"
	"errors"
	"fmt"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
)

const (
	directoryType = "directory"
	fileType      = "file"
	userKind      = "user"
	groupKind     = "group"
)

const (
	openPermission       = "open"
	managePermission     = "manage"
	createPermission     = "create"
	renamePermission     = "rename"
	movePermission       = "move"
	deletePermission     = "delete"
	sharePermission      = "share"
	restrictPermission   = "restrict"
	unrestrictPermission = "unrestrict"

	administerGroupsPermission = "administer_groups"
)

// Service runs a caller's operations on the tree and on groups. Its methods are
// safe for concurrent use.
type Service struct {
	deps  Dependencies
	store *store
}

// Dependencies is what a [Service] is built from. Every field is required.
type Dependencies struct {
	// DB is the session the Service reads records through.
	DB sqlate.Session

	// Authority answers the check of each operation.
	Authority *access.Authority

	// Lists builds the lists.
	Lists *lists.Service

	// Changes makes the changes.
	Changes *changes.Service

	// Groups reads which groups exist.
	Groups *groups.Service

	// Sharing reads who has access to an item, and who is in a group.
	Sharing *sharing.Service
}

// New returns the Service over d. It compiles the statements and performs no
// I/O. It panics when a field is nil, and names it.
func New(d Dependencies) (*Service, error) {
	switch {
	case d.DB == nil:
		panic("items: New requires a DB")
	case d.Authority == nil:
		panic("items: New requires an Authority")
	case d.Lists == nil:
		panic("items: New requires Lists")
	case d.Changes == nil:
		panic("items: New requires Changes")
	case d.Groups == nil:
		panic("items: New requires Groups")
	case d.Sharing == nil:
		panic("items: New requires Sharing")
	}
	st, err := newStore()
	if err != nil {
		return nil, err
	}
	return &Service{deps: d, store: st}, nil
}

// Verify prepares every statement against the database, so one the schema
// no longer satisfies fails at startup.
func (s *Service) Verify(ctx context.Context) error {
	if err := s.store.verify(ctx, s.deps.DB); err != nil {
		return fmt.Errorf("items: verify: %w", err)
	}
	return nil
}

// OpenDirectory returns the record of the directory with id, for a caller
// who may open it.
func (s *Service) OpenDirectory(ctx context.Context, caller, id string) (Directory, error) {
	d, err := s.store.openDirectory(ctx, s.deps.DB, id)
	if err != nil {
		return Directory{}, fmt.Errorf("items: open directory %s: %w", id, err)
	}
	if err := s.authorize(ctx, caller, openPermission, access.Resource{Type: directoryType, ID: d.ID}); err != nil {
		return Directory{}, fmt.Errorf("items: open directory %s: %w", id, err)
	}
	return d, nil
}

// OpenFile returns the record of the file with id, for a caller who may open
// it.
func (s *Service) OpenFile(ctx context.Context, caller, id string) (File, error) {
	f, err := s.store.openFile(ctx, s.deps.DB, id)
	if err != nil {
		return File{}, fmt.Errorf("items: open file %s: %w", id, err)
	}
	if err := s.authorize(ctx, caller, openPermission, access.Resource{Type: fileType, ID: f.ID}); err != nil {
		return File{}, fmt.Errorf("items: open file %s: %w", id, err)
	}
	return f, nil
}

// DirectoryPage returns one page of the directory with id, for a caller who
// may open it, as lists.Service.DirectoryPage builds it.
func (s *Service) DirectoryPage(ctx context.Context, caller, id string, page lists.Page) (lists.Listing, error) {
	d, err := s.OpenDirectory(ctx, caller, id)
	if err != nil {
		return lists.Listing{}, err
	}
	return s.deps.Lists.DirectoryPage(ctx, caller, d.ID, page, lists.ListOptions{SkipOpenCheck: true})
}

// SharedWithMe returns one page of the items caller holds a grant on, as
// lists.Service.SharedWithMe builds it: empty for a caller with no grants.
func (s *Service) SharedWithMe(ctx context.Context, caller string, page lists.Page) (lists.Listing, error) {
	return s.deps.Lists.SharedWithMe(ctx, caller, page, lists.ListOptions{})
}

// Search returns one page of the items caller may see whose names contain
// term, as lists.Service.Search builds it: empty for a caller with no
// grants.
func (s *Service) Search(ctx context.Context, caller, term string, page lists.Page) (lists.Listing, error) {
	return s.deps.Lists.Search(ctx, caller, term, page, lists.ListOptions{})
}

// CreateDirectory creates a directory in the directory with parentID, for a
// caller who may create in it, and returns its record. It inherits access, and
// no one is granted any on it, the caller included.
//
// A command that doesn't validate is an [InvalidError], before any check. A
// parent moved, renamed, or marked for deletion while the caller was being
// checked is tree.ErrStale, a directory below the level limit
// changes.ErrTooDeep, and a taken name blobfs.ErrNameTaken, or
// blobfs.ErrDeleting while the item that holds it is being deleted. None of
// them records anything. A [NotAppliedError] means the directory is recorded,
// and a changes.ErrUncertain that it may be.
func (s *Service) CreateDirectory(ctx context.Context, caller, parentID string, c CreateDirectory) (Directory, error) {
	var created blobfs.Directory
	err := s.createIn(ctx, caller, parentID, c, func(parent located) (id string, err error) {
		created, _, err = s.deps.Changes.CreateDirectory(ctx, parent.ID, parent.version, c.Name)
		return created.ID, err
	})
	if err != nil {
		return Directory{}, fmt.Errorf("items: create directory in %s: %w", parentID, err)
	}
	return Directory{ID: created.ID, ParentID: created.ParentID, Name: created.Name, Version: created.Version}, nil
}

// CreateFile creates a file with no contents in the directory with parentID,
// for a caller who may create in it, and returns its record. Its access and
// its errors are [Service.CreateDirectory]'s, except that a file adds no
// level, so it is never changes.ErrTooDeep.
func (s *Service) CreateFile(ctx context.Context, caller, parentID string, c CreateFile) (File, error) {
	var created blobfs.File
	err := s.createIn(ctx, caller, parentID, c, func(parent located) (id string, err error) {
		created, _, err = s.deps.Changes.CreateFile(ctx, parent.ID, parent.version, c.Name, c.Type)
		return created.ID, err
	})
	if err != nil {
		return File{}, fmt.Errorf("items: create file in %s: %w", parentID, err)
	}
	return File{ID: created.ID, ParentID: created.DirectoryID, Name: created.Name, Version: created.Version, Type: created.ContentType, Size: *created.Size}, nil
}

// AccessList returns one page of the grants that give access to item, a
// directory or a file, for a caller who may share it, as
// sharing.Service.AccessList builds it. Every page checks share again.
func (s *Service) AccessList(ctx context.Context, caller string, item access.Resource, page sharing.Page) (sharing.AccessList, error) {
	found, err := s.permit(ctx, caller, sharePermission, item)
	if err != nil {
		return sharing.AccessList{}, fmt.Errorf("items: access to %s %s: %w", item.Type, item.ID, err)
	}
	return s.deps.Sharing.AccessList(ctx, found.Resource, page)
}

type command interface {
	Validate() error
}

func (s *Service) createIn(ctx context.Context, caller, parentID string, c command, run func(parent located) (id string, err error)) error {
	if err := c.Validate(); err != nil {
		return err
	}
	parent, err := s.permit(ctx, caller, createPermission, access.Resource{Type: directoryType, ID: parentID})
	if err != nil {
		return err
	}
	id, err := run(parent)
	return outcome(id, err)
}

func outcome(id string, err error) error {
	if errors.Is(err, changes.ErrNotApplied) {
		return &NotAppliedError{ID: id, Err: err}
	}
	return err
}

// Rename renames item, a directory or a file, for a caller who may rename it,
// and returns its new version. A rename changes no one's access.
//
// version is the item's as the caller knows it. An item that isn't at it, or
// that is moved, renamed, or marked for deletion while the caller is being
// checked, is tree.ErrVersionMismatch, which only a caller who may rename the
// item learns. The root is changes.ErrRoot. A name that blobfs refuses is an
// [InvalidError], before any check, and a taken one is refused as
// [Service.CreateDirectory] refuses it. None of them renames the item. A
// changes.ErrUncertain means that it may be renamed.
func (s *Service) Rename(ctx context.Context, caller string, item access.Resource, version int64, r Rename) (int64, error) {
	renamed, err := s.rename(ctx, caller, item, version, r)
	if err != nil {
		return 0, fmt.Errorf("items: rename %s %s: %w", item.Type, item.ID, err)
	}
	return renamed, nil
}

func (s *Service) rename(ctx context.Context, caller string, item access.Resource, version int64, r Rename) (int64, error) {
	if err := r.Validate(); err != nil {
		return 0, err
	}
	found, err := s.permit(ctx, caller, renamePermission, item)
	if err != nil {
		return 0, err
	}
	return s.deps.Changes.Rename(ctx, found.Resource, version, r.Name)
}

// Move moves item, a directory or a file, into the directory m names, for a
// caller who may move the item and create in that directory, and returns the
// item's new version. It returns no more of the record, because a caller who
// manages the item may move it and not open it. The item's access is then
// what its new place and its own grants give.
//
// version, the root, and a taken name are refused as [Service.Rename] refuses
// them. A parent that isn't a UUID is an [InvalidError], before any check. The
// new parent is refused as [Service.CreateDirectory] refuses its parent. The
// directory the item is in is changes.ErrAlreadyThere, a directory moved into
// itself or beneath itself blobfs.ErrCycle, and a directory that the move
// would put below the level limit, or that holds one it would,
// changes.ErrTooDeep. None of them records anything. A [NotAppliedError]
// means the move is recorded, and a changes.ErrUncertain that it may be.
func (s *Service) Move(ctx context.Context, caller string, item access.Resource, version int64, m Move) (int64, error) {
	moved, err := s.move(ctx, caller, item, version, m)
	if err != nil {
		return 0, fmt.Errorf("items: move %s %s: %w", item.Type, item.ID, err)
	}
	return moved, nil
}

func (s *Service) move(ctx context.Context, caller string, item access.Resource, version int64, m Move) (int64, error) {
	destination, err := m.destination()
	if err != nil {
		return 0, err
	}
	found, err := s.permit(ctx, caller, movePermission, item)
	if err != nil {
		return 0, err
	}
	into, err := s.permit(ctx, caller, createPermission, destination)
	if err != nil {
		return 0, err
	}
	moved, _, err := s.deps.Changes.Move(ctx, found.Resource, version, into.ID, into.version)
	return moved, outcome(found.ID, err)
}

// DeleteFile deletes the file with id, for a caller who may delete it. From
// then on the file is missing to every operation and every list, and its name
// is free.
//
// version is refused as [Service.Rename] refuses it. A file deleted while the
// caller is being checked is blobfs.ErrNotFound. Neither deletes the file. A
// changes.ErrUncertain means that it may be deleted. A changes.ErrNotCleared
// means that it is, and that its name may still be taken until the sweeper
// finishes the cleanup.
func (s *Service) DeleteFile(ctx context.Context, caller, id string, version int64) error {
	found, err := s.permit(ctx, caller, deletePermission, access.Resource{Type: fileType, ID: id})
	if err == nil {
		err = s.deps.Changes.DeleteFile(ctx, found.ID, version)
	}
	if err != nil {
		return fmt.Errorf("items: delete file %s: %w", id, err)
	}
	return nil
}

// DeleteDirectory deletes the directory with id and everything in it, for a
// caller who may delete it. That caller manages all it holds, what it can't open
// included. From then on each of them is missing to every operation and every
// list. The sweeper then frees the directory's name.
//
// version is refused as [Service.Rename] refuses it, and the root is
// changes.ErrRoot. A directory deleted while the caller is being checked is
// blobfs.ErrNotFound. None of them deletes anything. A changes.ErrUncertain
// means that the directory may be deleted.
func (s *Service) DeleteDirectory(ctx context.Context, caller, id string, version int64) error {
	found, err := s.permit(ctx, caller, deletePermission, access.Resource{Type: directoryType, ID: id})
	if err == nil {
		err = s.deps.Changes.DeleteDirectory(ctx, found.ID, version)
	}
	if err != nil {
		return fmt.Errorf("items: delete directory %s: %w", id, err)
	}
	return nil
}

type located struct {
	access.Resource
	version int64
}

func (s *Service) permit(ctx context.Context, caller, permission string, item access.Resource) (located, error) {
	found, err := s.locate(ctx, item)
	if err != nil {
		return located{}, err
	}
	return found, s.authorize(ctx, caller, permission, found.Resource)
}

func (s *Service) locate(ctx context.Context, item access.Resource) (located, error) {
	if item.Type == fileType {
		f, err := s.store.openFile(ctx, s.deps.DB, item.ID)
		return located{access.Resource{Type: fileType, ID: f.ID}, f.Version}, err
	}
	d, err := s.store.openDirectory(ctx, s.deps.DB, item.ID)
	return located{access.Resource{Type: directoryType, ID: d.ID}, d.Version}, err
}

// Restrict restricts the directory with id, so it uses its own grants alone,
// for a caller who may restrict it. Restricting a restricted directory
// succeeds and applies the restriction again.
//
// The root is changes.ErrRoot. A directory moved, renamed, or marked for
// deletion while the caller was being checked is tree.ErrStale. Neither
// records anything. A [NotAppliedError] means the change is recorded, and a
// changes.ErrUncertain that it may be.
func (s *Service) Restrict(ctx context.Context, caller, id string) error {
	return s.changeDirectory(ctx, caller, id, restrictPermission, s.deps.Changes.Restrict)
}

// Unrestrict lets the directory with id inherit again, for a caller who may
// unrestrict it. Unrestricting a directory that inherits succeeds. Its errors
// are [Service.Restrict]'s.
func (s *Service) Unrestrict(ctx context.Context, caller, id string) error {
	return s.changeDirectory(ctx, caller, id, unrestrictPermission, s.deps.Changes.Unrestrict)
}

type change func(ctx context.Context, id string, version int64) (token string, err error)

func (s *Service) changeDirectory(ctx context.Context, caller, id, permission string, run change) error {
	d, err := s.permit(ctx, caller, permission, access.Resource{Type: directoryType, ID: id})
	if err == nil {
		_, err = run(ctx, d.ID, d.version)
	}
	if err = outcome(d.ID, err); err != nil {
		return fmt.Errorf("items: %s directory %s: %w", permission, id, err)
	}
	return nil
}

// Grant gives g.Holder the role g.Role on item, a directory or a file, in place
// of any other it has there, for a caller who may share the item. Granting the
// role it has succeeds and applies it again.
//
// A command that doesn't validate is an [InvalidError], before any check. An
// item moved, renamed, or marked for deletion while the caller was being
// checked is tree.ErrStale, a group that doesn't exist groups.ErrNotFound, and
// a lower role for the last user who owns the root sharing.ErrLastOwner. None
// of them records anything. A [NotAppliedError] means the grant is recorded,
// and a changes.ErrUncertain that it may be.
func (s *Service) Grant(ctx context.Context, caller string, item access.Resource, g Grant) error {
	return s.share(ctx, item, g, sharing.Entry{Holder: g.Holder.subject(), Role: g.Role, By: caller})
}

// Revoke takes back whatever role r.Holder has on item, a directory or a file,
// for a caller who may share the item. Revoking from a holder that has none
// succeeds, as does revoking from a group the service has no record of. What
// the holder is granted above the item, or through a group, stays. Its errors
// are [Service.Grant]'s.
func (s *Service) Revoke(ctx context.Context, caller string, item access.Resource, r Revoke) error {
	return s.share(ctx, item, r, sharing.Entry{Holder: r.Holder.subject(), Role: sharing.NoRole, By: caller})
}

func (s *Service) share(ctx context.Context, item access.Resource, c command, e sharing.Entry) error {
	err := c.Validate()
	if err == nil {
		var found located
		if found, err = s.permit(ctx, e.By, sharePermission, item); err == nil {
			e.On = found.Resource
			_, err = s.deps.Changes.ChangeGrant(ctx, e, found.version)
			err = outcome(found.ID, err)
		}
	}
	if err != nil {
		return fmt.Errorf("items: share %s %s: %w", item.Type, item.ID, err)
	}
	return nil
}

// Groups returns one page of every group's id and name, as groups.Service.List
// builds it. Any caller may list them, so it asks the authority nothing.
func (s *Service) Groups(ctx context.Context, page groups.Page) (groups.Listing, error) {
	return s.deps.Groups.List(ctx, page)
}

// CreateGroup creates a group with no members, for a caller who may administer
// groups, and returns its record. The caller isn't put in it.
//
// A command that doesn't validate is an [InvalidError], before any check, and a
// name another group has groups.ErrNameTaken. Neither records anything. A
// changes.ErrUncertain means that the group may be recorded.
func (s *Service) CreateGroup(ctx context.Context, caller string, n NameGroup) (groups.Group, error) {
	var created groups.Group
	err := s.administerGroups(ctx, caller, n, func() (err error) {
		created, err = s.deps.Changes.CreateGroup(ctx, n.Name)
		return err
	})
	if err != nil {
		return groups.Group{}, fmt.Errorf("items: create group: %w", err)
	}
	return created, nil
}

// RenameGroup gives the group with id the name n holds, for a caller who may
// administer groups. A rename changes no one's access. A missing group is
// groups.ErrNotFound, which only such a caller learns. Its other errors are
// [Service.CreateGroup]'s.
func (s *Service) RenameGroup(ctx context.Context, caller, id string, n NameGroup) error {
	err := s.administerGroups(ctx, caller, n, func() error { return s.deps.Changes.RenameGroup(ctx, id, n.Name) })
	if err != nil {
		return fmt.Errorf("items: rename group %s: %w", id, err)
	}
	return nil
}

// DeleteGroup deletes the group with id, for a caller who may administer groups,
// with its members still in it. Its members lose what it was granted, every list
// of groups and of grants loses the group, and its name is free. It takes no
// version, and a missing group is groups.ErrNotFound.
//
// A [NotAppliedError] means that the group is deleted, and that its members may
// keep what it was granted until the sweeper finishes. A changes.ErrUncertain
// means that it may be deleted.
func (s *Service) DeleteGroup(ctx context.Context, caller, id string) error {
	err := s.permitGroups(ctx, caller)
	if err == nil {
		err = outcome(id, s.deps.Changes.DeleteGroup(ctx, id))
	}
	if err != nil {
		return fmt.Errorf("items: delete group %s: %w", id, err)
	}
	return nil
}

// Members returns one page of the direct members of the group with id, for a
// caller who may administer groups, as sharing.Service.Members builds it. Every
// page checks that again. A missing group is groups.ErrNotFound.
func (s *Service) Members(ctx context.Context, caller, id string, page sharing.MemberPage) (sharing.MemberList, error) {
	err := s.permitGroups(ctx, caller)
	if err == nil {
		_, err = s.deps.Groups.Find(ctx, s.deps.DB, id)
	}
	if err != nil {
		return sharing.MemberList{}, fmt.Errorf("items: members of group %s: %w", id, err)
	}
	return s.deps.Sharing.Members(ctx, id, page)
}

// AddMember puts a.Member, a user or a group, in the group with id, for a
// caller who may administer groups. The member then has what the group is
// granted, and so has every member of a group that is put in it. Adding one
// already there succeeds and applies it again.
//
// A command that doesn't validate is an [InvalidError], before any check, and a
// missing group, either of the two, groups.ErrNotFound. A group that would be
// inside itself is groups.ErrCycle, and a chain of nested groups that would be
// too long groups.ErrChainTooLong. None of them records anything. A
// [NotAppliedError] means the change is recorded, and a changes.ErrUncertain
// that it may be.
func (s *Service) AddMember(ctx context.Context, caller, id string, a AddMember) error {
	return s.changeMember(ctx, id, a, sharing.Entry{Holder: a.Member.subject(), Role: sharing.RoleMember, By: caller})
}

// RemoveMember takes r.Member out of the group with id, for a caller who may
// administer groups. What the member is granted itself, or through another
// group, stays. Removing one that isn't in the group succeeds, as does removing
// a group the service has no record of. Its errors are otherwise
// [Service.AddMember]'s.
func (s *Service) RemoveMember(ctx context.Context, caller, id string, r RemoveMember) error {
	return s.changeMember(ctx, id, r, sharing.Entry{Holder: r.Member.subject(), Role: sharing.NoRole, By: caller})
}

func (s *Service) changeMember(ctx context.Context, id string, c command, e sharing.Entry) error {
	e.On = sharing.GroupResource(id)
	err := s.administerGroups(ctx, e.By, c, func() error {
		_, err := s.deps.Changes.ChangeMember(ctx, e)
		return outcome(id, err)
	})
	if err != nil {
		return fmt.Errorf("items: change a member of group %s: %w", id, err)
	}
	return nil
}

func (s *Service) administerGroups(ctx context.Context, caller string, c command, run func() error) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := s.permitGroups(ctx, caller); err != nil {
		return err
	}
	return run()
}

func (s *Service) permitGroups(ctx context.Context, caller string) error {
	root := access.Resource{Type: directoryType, ID: blobfs.RootID}
	allowed, err := s.allowed(ctx, caller, administerGroupsPermission, root)
	if err == nil && !allowed {
		err = ErrForbidden
	}
	return err
}

func (s *Service) authorize(ctx context.Context, caller, permission string, item access.Resource) error {
	allowed, err := s.allowed(ctx, caller, permission, item)
	if err != nil || allowed {
		return err
	}
	for _, reveals := range []string{openPermission, managePermission} {
		if reveals == permission {
			continue
		}
		visible, err := s.allowed(ctx, caller, reveals, item)
		if err != nil {
			return err
		}
		if visible {
			return ErrForbidden
		}
	}
	return ErrNotFound
}

func (s *Service) allowed(ctx context.Context, caller, permission string, item access.Resource) (bool, error) {
	allowed, err := s.deps.Authority.Evaluate(ctx, access.Consistent(), access.Evaluation{
		Subject:  sharing.User(caller),
		Action:   access.Action{Name: permission},
		Resource: item,
	})
	if err != nil {
		return false, fmt.Errorf("%s: %w: %w", permission, ErrUnanswered, err)
	}
	return allowed, nil
}
