package groups

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"uuid"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/query"
)

// Service is the record of groups in PostgreSQL. Its methods are safe for
// concurrent use.
type Service struct {
	db    sqlate.Session
	store *store
}

// New returns the Service over the tree's database, and panics when db is nil.
// It compiles the statements and performs no I/O.
func New(db sqlate.Session) (*Service, error) {
	if db == nil {
		panic("groups: New requires a DB")
	}
	st, err := newStore()
	if err != nil {
		return nil, err
	}
	return &Service{db: db, store: st}, nil
}

// Verify prepares every statement against the database, so one the schema no
// longer satisfies fails at startup.
func (s *Service) Verify(ctx context.Context) error {
	if err := s.store.verify(ctx, s.db); err != nil {
		return fmt.Errorf("groups: verify: %w", err)
	}
	return nil
}

// Create records a new group named name, under a UUID it makes, through session,
// and returns it. A name another group has is [ErrNameTaken]. It expects a name
// that [ValidateName] takes.
func (s *Service) Create(ctx context.Context, session sqlate.Session, name string) (Group, error) {
	g := newGroup(name)
	if err := taken(s.store.create(ctx, session, g)); err != nil {
		return Group{}, fmt.Errorf("groups: create %q: %w", g.Name, err)
	}
	return g, nil
}

// Ensure returns the group named name, recording it when it is absent. Its id is
// the one to write its members and its grants to the access engine under. A
// name that [ValidateName] refuses is refused so.
func (s *Service) Ensure(ctx context.Context, name string) (Group, error) {
	if err := ValidateName(name); err != nil {
		return Group{}, err
	}
	g, err := s.store.ensure(ctx, s.db, newGroup(name))
	if err != nil {
		return Group{}, fmt.Errorf("groups: ensure %q: %w", name, err)
	}
	return g, nil
}

func newGroup(name string) Group {
	return Group{ID: uuid.New().String(), Name: blobfs.NormalizeName(name)}
}

// Rename gives the group with id the name, through session. Giving it the name
// it has succeeds. A missing group is [ErrNotFound], and a name is refused as
// [Service.Create] refuses it.
func (s *Service) Rename(ctx context.Context, session sqlate.Session, id, name string) error {
	renamed, err := s.store.rename(ctx, session, Group{ID: id, Name: blobfs.NormalizeName(name)})
	if err = taken(err); err == nil && renamed == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("groups: rename %s: %w", id, err)
	}
	return nil
}

func taken(err error) error {
	if errors.Is(err, sqlate.ErrUniqueViolation) {
		return ErrNameTaken
	}
	return err
}

// Find returns the group with id, read through session. A missing one is
// [ErrNotFound].
func (s *Service) Find(ctx context.Context, session sqlate.Session, id string) (Group, error) {
	g, err := s.store.find(ctx, session, id)
	if err = found(err); err != nil {
		return Group{}, fmt.Errorf("groups: find %s: %w", id, err)
	}
	return g, nil
}

// Hold keeps the group with id from being deleted until session's transaction
// ends, so session must be one. It waits for a transaction that is deleting the
// group, and a missing one is [ErrNotFound]. Holders of one group don't wait on
// each other.
func (s *Service) Hold(ctx context.Context, session sqlate.Session, id string) error {
	if err := found(s.store.hold(ctx, session, id)); err != nil {
		return fmt.Errorf("groups: hold %s: %w", id, err)
	}
	return nil
}

func found(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// List returns one page of every group, ordered by name. A cursor the list
// didn't issue is [ErrCursor].
func (s *Service) List(ctx context.Context, page Page) (Listing, error) {
	c, err := s.store.page(ctx, s.db, page.Size, page.After)
	if errors.As(err, new(*query.CursorError)) {
		return Listing{}, ErrCursor
	}
	if err != nil {
		return Listing{}, fmt.Errorf("groups: list: %w", err)
	}
	return Listing{Groups: c.Items, Next: c.Next, Total: c.Total}, nil
}
