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

// Service is the record in PostgreSQL of the groups and of which are inside
// which. Its methods are safe for concurrent use.
type Service struct {
	db    *sqlate.DB
	store *store
}

// New returns the Service over the tree's database, and panics when db is nil.
// It compiles the statements and performs no I/O.
func New(db *sqlate.DB) (*Service, error) {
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

// Hold keeps the group with id from being deleted or given another name until
// session's transaction ends, so session must be one. It waits for a
// transaction that is doing either, and a missing group is [ErrNotFound], as is
// an id that isn't a UUID as [Service.Create] writes one, in lower case, which
// the access engine can hold and no record here does. Holders of one group don't
// wait on each other.
func (s *Service) Hold(ctx context.Context, session sqlate.Session, id string) error {
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return fmt.Errorf("groups: hold %s: %w", id, ErrNotFound)
	}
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

// LockNesting takes the lock on which groups are nested until tx ends, so
// changes to that run one at a time. [Service.Nest], [Service.Unnest], and the
// commit that follows either need it. A transaction that also calls
// [Service.Hold] takes this lock first.
func (s *Service) LockNesting(ctx context.Context, tx *sqlate.Tx) error {
	if err := s.store.lockNesting(ctx, tx); err != nil {
		return fmt.Errorf("groups: lock the nesting: %w", err)
	}
	return nil
}

// Nest records the group with memberID as directly inside the group with
// groupID, through session, whose transaction holds the lock of
// [Service.LockNesting] and both groups. One already there stays.
//
// It is [ErrCycle] when the two are one group, or the outer is already inside
// the inner, and [ErrChainTooLong] when the longest chain through both would
// hold more than [MaxChain] groups. It counts the groups recorded here alone,
// so not a link that only the access engine holds. Neither refusal records
// anything.
func (s *Service) Nest(ctx context.Context, session sqlate.Session, groupID, memberID string) error {
	err := s.nest(ctx, session, groupID, memberID)
	if err != nil {
		return fmt.Errorf("groups: nest %s in %s: %w", memberID, groupID, err)
	}
	return nil
}

func (s *Service) nest(ctx context.Context, session sqlate.Session, groupID, memberID string) error {
	made, err := s.store.chain(ctx, session, groupID, memberID, MaxChain)
	if err != nil {
		return err
	}
	if made.cycle {
		return ErrCycle
	}
	if made.groups > MaxChain {
		return ErrChainTooLong
	}
	return s.store.nest(ctx, session, groupID, memberID)
}

// Unnest removes the record that the group with memberID is directly inside the
// group with groupID, through session, whose transaction holds the lock of
// [Service.LockNesting]. Removing one that isn't recorded succeeds, whatever
// its id.
//
// A removal breaks no limit. It needs the lock because it can't see an add of
// the same link that hasn't committed: it would remove nothing, and the add
// would then outlive it.
func (s *Service) Unnest(ctx context.Context, session sqlate.Session, groupID, memberID string) error {
	if err := s.store.unnest(ctx, session, groupID, memberID); err != nil {
		return fmt.Errorf("groups: take %s out of %s: %w", memberID, groupID, err)
	}
	return nil
}

// Nested reports whether the group with memberID is recorded as directly inside
// the group with groupID, read through session.
func (s *Service) Nested(ctx context.Context, session sqlate.Session, groupID, memberID string) (bool, error) {
	nested, err := s.store.nested(ctx, session, groupID, memberID)
	if err != nil {
		return false, fmt.Errorf("groups: whether %s is in %s: %w", memberID, groupID, err)
	}
	return nested, nil
}

// EnsureNested records the group with memberID as directly inside the group with
// groupID, in a transaction of its own, and is how a program that writes that
// membership to the access engine itself makes it known to the service. It
// refuses what [Service.Nest] refuses, and a missing group is [ErrNotFound], so
// a program calls it before it writes the membership.
func (s *Service) EnsureNested(ctx context.Context, groupID, memberID string) error {
	_, err := s.db.Transact(ctx, func(tx *sqlate.Tx) (struct{}, error) {
		if err := s.LockNesting(ctx, tx); err != nil {
			return struct{}{}, err
		}
		for _, id := range []string{groupID, memberID} {
			if err := s.Hold(ctx, tx, id); err != nil {
				return struct{}{}, err
			}
		}
		return struct{}{}, s.Nest(ctx, tx, groupID, memberID)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return err
}

// Delete removes the group with id, and the records of which groups it is inside
// and which are inside it, through session, whose transaction holds the lock of
// [Service.LockNesting]. It waits for the transactions that hold the group. From
// the commit the group's name is free, and [Service.Sweep] finds the group until
// its cleanup in the access engine is done. A missing group is [ErrNotFound].
func (s *Service) Delete(ctx context.Context, session sqlate.Session, id string) error {
	deleted, err := s.store.delete(ctx, session, id)
	if err == nil && deleted == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("groups: delete %s: %w", id, err)
	}
	return nil
}

// Sweep runs one pass over the deleted groups that opts.Age covers: it clears
// each, then forgets it. It reports whether another pass can do more. A group it
// can't clear or forget stays, and the pass goes on and returns those failures
// joined. Ending ctx ends the pass, and a later one takes what is left.
func (s *Service) Sweep(ctx context.Context, opts SweepOptions) (bool, error) {
	var failed []error
	forgotten, after := 0, uuid.Nil().String()
	for {
		due, err := s.store.due(ctx, s.db, after, opts)
		if err != nil {
			return false, errors.Join(append(failed, fmt.Errorf("groups: sweep: %w", err))...)
		}
		for _, id := range due {
			err := opts.Clear(ctx, id)
			if err == nil {
				err = s.store.forget(ctx, s.db, id)
			}
			if err != nil {
				failed = append(failed, fmt.Errorf("groups: sweep %s: %w", id, err))
			} else {
				forgotten++
			}
			if ctx.Err() != nil {
				return false, errors.Join(failed...)
			}
			if forgotten == opts.Batch {
				return true, errors.Join(failed...)
			}
			after = id
		}
		if len(due) < opts.Batch {
			return false, errors.Join(failed...)
		}
	}
}

// List returns one page of every group, ordered by name. A cursor the list
// didn't issue is [ErrCursor].
func (s *Service) List(ctx context.Context, page Page) (Listing, error) {
	c, err := s.store.list(ctx, s.db, page.Size, page.After)
	if errors.As(err, new(*query.CursorError)) {
		return Listing{}, ErrCursor
	}
	if err != nil {
		return Listing{}, fmt.Errorf("groups: list: %w", err)
	}
	return Listing{Groups: c.Items, Next: c.Next, Total: c.Total}, nil
}
