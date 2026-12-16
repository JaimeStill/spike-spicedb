package sharing

import (
	"context"
	"errors"
	"fmt"

	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const directoryType = "directory"

// Service reads who has access to an item. Its methods are safe for
// concurrent use.
type Service struct {
	db        sqlate.Session
	inspector *access.Inspector
	store     *store
}

// New returns the Service that reads the tree through db and grants through
// inspector, and panics when either is nil. It compiles the statement and
// reaches neither store.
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
		found, err := s.inspector.Relationships(ctx, access.Consistent(), here.inspection(s.limit(room), at.Token))
		if errors.Is(err, access.ErrInvalidToken) || errors.Is(err, access.ErrTokenMismatch) {
			return AccessPage{}, ErrCursor
		}
		if err != nil {
			return AccessPage{}, fmt.Errorf("sharing: access to %s %s: %w: %w", item.Type, item.ID, ErrUnanswered, err)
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

func (s *Service) limit(room int) int {
	return min(max(room, 1), s.inspector.Limits().MaxRelationships)
}
