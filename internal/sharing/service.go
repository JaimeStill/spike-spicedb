package sharing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const (
	directoryType = "directory"
	userType      = "user"
	groupType     = "group"
)

const (
	ownersPage    = 100
	ownersTimeout = 2 * time.Second
)

// Service reads who has access to an item and who is in a group, and keeps the
// log of changes to grants and memberships. Its methods are safe for concurrent
// use.
type Service struct {
	db        sqlate.Session
	inspector *access.Inspector
	store     *store
}

// New returns the Service that reads the tree through db, and grants and
// members through inspector, and panics when either is nil. It compiles the
// statements and reaches neither store.
func New(db sqlate.Session, inspector *access.Inspector) (*Service, error) {
	if db == nil {
		panic("sharing: New requires a DB")
	}
	if inspector == nil {
		panic("sharing: New requires an Inspector")
	}
	st, err := newStore()
	if err != nil {
		return nil, err
	}
	return &Service{db: db, inspector: inspector, store: st}, nil
}

// Verify prepares every statement against the database, so one the schema no
// longer satisfies fails at startup.
func (s *Service) Verify(ctx context.Context) error {
	if err := s.store.verify(ctx, s.db); err != nil {
		return fmt.Errorf("sharing: verify: %w", err)
	}
	return nil
}

// AccessList returns one page of the grants that give access to item, a
// directory or a file: its own, then each directory's above it, nearest
// first. It checks no one's access, so its caller checks share on the item
// before every page.
//
// PostgreSQL says which directories are above the item and which are
// restricted, as it does for every change. Above a restricted directory only
// owners' grants reach the item, so the list holds those alone there, as
// ManageOnly.
//
// The grants are read fully consistent. A page that continues partway through
// one directory's grants reads them as they were when the list reached that
// directory, so it neither skips nor repeats one, and shows a grant revoked
// since; a list begun again doesn't. An item or a directory above it moved,
// restricted, or unrestricted between two pages is [ErrTreeChanged].
func (s *Service) AccessList(ctx context.Context, item access.Resource, page Page) (AccessPage, error) {
	directories, err := s.store.directoriesAbove(ctx, s.db, item)
	if err != nil {
		return AccessPage{}, fmt.Errorf("sharing: access to %s %s: %w", item.Type, item.ID, err)
	}
	if len(directories) == 0 {
		return AccessPage{}, ErrNotFound
	}
	c := chainOf(item, directories)
	at, err := c.decode(page.After)
	if err != nil {
		return AccessPage{}, err
	}
	var grants []Grant
	for at.Place < len(c) {
		here, room := c[at.Place], page.Size-len(grants)
		found, err := s.read(ctx, here.inspection(s.limit(room), at.Token))
		if err != nil {
			return AccessPage{}, fmt.Errorf("sharing: access to %s %s: %w", item.Type, item.ID, err)
		}
		held := here.grants(found.Relationships)
		if room == 0 && len(held) > 0 {
			return AccessPage{Grants: grants, Next: c.encode(at)}, nil
		}
		grants = append(grants, held...)
		at = at.after(found.Token)
	}
	return AccessPage{Grants: grants}, nil
}

// Members returns one page of the direct members of the group with id, users
// and groups, in the access engine's order. A group among them is one member,
// never its own members. It checks no one's access, and doesn't look for the
// group's record, so a group with no members and one that doesn't exist are
// both empty.
//
// The members are read fully consistent, so the first page shows an applied
// change at once. Later pages read them as they were for the first, so they
// neither skip nor repeat one.
func (s *Service) Members(ctx context.Context, id string, page MemberPage) (MemberList, error) {
	var members []access.Subject
	inspection := access.Inspection{Resource: GroupResource(id), Relation: string(RoleMember), Token: string(page.After)}
	for {
		room := page.Size - len(members)
		inspection.Limit = s.limit(room)
		found, err := s.read(ctx, inspection)
		if err != nil {
			return MemberList{}, fmt.Errorf("sharing: members of %s: %w", id, err)
		}
		if room == 0 && len(found.Relationships) > 0 {
			return MemberList{Members: members, Next: MemberCursor(inspection.Token)}, nil
		}
		for _, r := range found.Relationships {
			members = append(members, r.Subject)
		}
		if inspection.Token = found.Token; inspection.Token == "" {
			return MemberList{Members: members}, nil
		}
	}
}

func (s *Service) read(ctx context.Context, inspection access.Inspection) (access.RelationshipPage, error) {
	found, err := s.inspector.Relationships(ctx, access.Consistent(), inspection)
	if errors.Is(err, access.ErrInvalidToken) || errors.Is(err, access.ErrTokenMismatch) {
		return access.RelationshipPage{}, ErrCursor
	}
	if err != nil {
		return access.RelationshipPage{}, fmt.Errorf("%w: %w", ErrUnanswered, err)
	}
	return found, nil
}

func (s *Service) limit(room int) int {
	return min(max(room, 1), s.inspector.Limits().MaxRelationships)
}

// Record adds e to the access log through session, the transaction that also
// records the change's event. It validates nothing.
func (s *Service) Record(ctx context.Context, session sqlate.Session, e Entry) error {
	if err := s.store.record(ctx, session, e); err != nil {
		return fmt.Errorf("sharing: record a change on %s %s: %w", e.On.Type, e.On.ID, err)
	}
	return nil
}

// Required returns what the log requires SpiceDB to hold between item and
// holder, read through session: a Touch for the role of the newest entry, and a
// Delete for every other role, so one write leaves the holder that role alone,
// or none after a revoke. On a group, [RoleMember] is the one role there is.
// The newest entry is the one added last, whatever order the entries committed
// in. With no entry it requires nothing, so a grant or a membership the service
// never changed stays as it is.
func (s *Service) Required(ctx context.Context, session sqlate.Session, item access.Resource, holder access.Subject) ([]access.Update, error) {
	newest, err := s.store.newest(ctx, session, item, holder.Type, holder.ID)
	if err != nil {
		return nil, fmt.Errorf("sharing: the newest change on %s %s: %w", item.Type, item.ID, err)
	}
	given, recorded := newest[holder.ID]
	if !recorded {
		return nil, nil
	}
	possible := rolesOn(item.Type)
	updates := make([]access.Update, len(possible))
	for i, role := range possible {
		operation := access.Delete
		if role == given {
			operation = access.Touch
		}
		updates[i] = access.Update{Operation: operation, Relationship: access.Relationship{Resource: item, Relation: string(role), Subject: holder}}
	}
	return updates, nil
}

// LockOwners takes the lock on the root's grants until tx ends, so changes to
// them run one at a time. [Service.KeepOwner] and the commit that follows it
// need it.
func (s *Service) LockOwners(ctx context.Context, tx *sqlate.Tx) error {
	if err := s.store.lockOwners(ctx, tx); err != nil {
		return fmt.Errorf("sharing: lock the root's owners: %w", err)
	}
	return nil
}

// KeepOwner is [ErrLastOwner] when e, a change on the root, would take the
// owner role from the last user who holds it there. The answer stays true only
// while session's transaction holds the lock of [Service.LockOwners]. It
// protects the root from having no owner, and grants no one anything.
//
// Another user counts as an owner when the access engine holds the grant, read
// fully consistent, and the log's newest entry for that user, if there is one,
// is not a revoke or a lower role. So a removal that is recorded and not yet
// applied counts as made, and an owner that is recorded and not yet applied
// doesn't count. The user e is about is an owner when its newest entry says so,
// or, with no entry, when the engine does. A group never counts.
//
// The read stops at the first other owner. It takes 100 grants at a time, and 2
// seconds in all, past which it is [ErrUnanswered], so a slow engine can't hold
// the lock for longer.
func (s *Service) KeepOwner(ctx context.Context, session sqlate.Session, e Entry) error {
	if e.Holder.Type != userType || e.Role == RoleOwner {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, ownersTimeout)
	defer cancel()
	root := access.Resource{Type: directoryType, ID: blobfs.RootID}
	newest, err := s.store.newest(ctx, session, root, userType, e.Holder.ID)
	if err != nil {
		return fmt.Errorf("sharing: the root's owners: %w", err)
	}
	role, recorded := newest[e.Holder.ID]
	if recorded && role != RoleOwner {
		return nil
	}
	owner := recorded
	owners := access.Inspection{Resource: root, Relation: string(RoleOwner), Limit: s.limit(ownersPage)}
	for {
		found, err := s.inspector.Relationships(ctx, access.Consistent(), owners)
		if err != nil {
			return fmt.Errorf("sharing: the root's owners: %w: %w", ErrUnanswered, err)
		}
		var others []string
		for _, r := range found.Relationships {
			switch {
			case r.Subject == e.Holder:
				owner = true
			case r.Subject.Type == userType:
				others = append(others, r.Subject.ID)
			}
		}
		remains, err := s.anyRemains(ctx, session, root, others)
		if err != nil || remains {
			return err
		}
		if owners.Token = found.Token; owners.Token == "" {
			break
		}
	}
	if owner {
		return ErrLastOwner
	}
	return nil
}

func (s *Service) anyRemains(ctx context.Context, session sqlate.Session, root access.Resource, owners []string) (bool, error) {
	if len(owners) == 0 {
		return false, nil
	}
	newest, err := s.store.newest(ctx, session, root, userType, owners...)
	if err != nil {
		return false, fmt.Errorf("sharing: the root's owners: %w", err)
	}
	return slices.ContainsFunc(owners, func(id string) bool {
		role, recorded := newest[id]
		return !recorded || role == RoleOwner
	}), nil
}
