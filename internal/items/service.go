package items

import (
	"context"
	"fmt"

	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
)

const (
	directoryType = "directory"
	fileType      = "file"
)

const (
	openPermission   = "open"
	managePermission = "manage"
)

// Service runs a caller's operations on the tree. Its methods are safe for
// concurrent use.
type Service struct {
	db        sqlate.Session
	authority *access.Authority
	lists     *lists.Service
	store     *store
}

// New returns the Service that reads records through db, checks each
// operation with authority, and lists through lister. It compiles the
// statements and performs no I/O. It panics when any is nil.
func New(db sqlate.Session, authority *access.Authority, lister *lists.Service) (*Service, error) {
	if db == nil {
		panic("items: New requires a DB")
	}
	if authority == nil {
		panic("items: New requires an Authority")
	}
	if lister == nil {
		panic("items: New requires a lists.Service")
	}
	st, err := newStore()
	if err != nil {
		return nil, err
	}
	return &Service{db: db, authority: authority, lists: lister, store: st}, nil
}

// Verify prepares every statement against the database, so one the schema
// no longer satisfies fails at startup.
func (s *Service) Verify(ctx context.Context) error {
	if err := s.store.verify(ctx, s.db); err != nil {
		return fmt.Errorf("items: verify: %w", err)
	}
	return nil
}

// OpenDirectory returns the record of the directory with id, for a caller
// who may open it.
func (s *Service) OpenDirectory(ctx context.Context, caller, id string) (Directory, error) {
	d, err := s.store.openDirectory(ctx, s.db, id)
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
	f, err := s.store.openFile(ctx, s.db, id)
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
	return s.lists.DirectoryPage(ctx, caller, d.ID, page, lists.ListOptions{SkipOpenCheck: true})
}

// SharedWithMe returns one page of the items caller holds a grant on, as
// lists.Service.SharedWithMe builds it: empty for a caller with no grants.
func (s *Service) SharedWithMe(ctx context.Context, caller string, page lists.Page) (lists.Listing, error) {
	return s.lists.SharedWithMe(ctx, caller, page, lists.ListOptions{})
}

// Search returns one page of the items caller may see whose names contain
// term, as lists.Service.Search builds it: empty for a caller with no
// grants.
func (s *Service) Search(ctx context.Context, caller, term string, page lists.Page) (lists.Listing, error) {
	return s.lists.Search(ctx, caller, term, page, lists.ListOptions{})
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
	allowed, err := s.authority.Evaluate(ctx, access.Consistent(), access.Evaluation{
		Subject:  access.Subject{Type: "user", ID: caller},
		Action:   access.Action{Name: permission},
		Resource: item,
	})
	if err != nil {
		return false, fmt.Errorf("%s: %w: %w", permission, ErrUnanswered, err)
	}
	return allowed, nil
}
