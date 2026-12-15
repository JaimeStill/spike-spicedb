package lists

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/query"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// Service builds the lists from the caller's answers from go-access's
// Authority and the tree it reads through a session. Its methods are safe
// for concurrent use.
type Service struct {
	db        sqlate.Session
	authority *access.Authority
	store     *store
}

// New returns the Service that reads the tree through db and asks
// authority, and panics when either is nil. It compiles the statements and
// reaches neither store; Verify checks the statements against the schema.
func New(db sqlate.Session, authority *access.Authority) (*Service, error) {
	if db == nil {
		panic("lists: New requires a DB")
	}
	if authority == nil {
		panic("lists: New requires an Authority")
	}
	st, err := newStore()
	if err != nil {
		return nil, err
	}
	return &Service{db: db, authority: authority, store: st}, nil
}

// Verify prepares every statement against the database, so one the schema
// no longer satisfies fails at startup.
func (s *Service) Verify(ctx context.Context) error {
	return s.store.verify(ctx, s.db)
}

const directoryList = "directory"

// DirectoryPage returns one page of the directory with directoryID as the
// user caller sees it, ordered by name, then kind, then id. It is
// ErrNotFound unless the caller may open the directory, which it checks
// unless opts.SkipOpenCheck says its own caller has. The page holds
// every file and inheriting subdirectory, every restricted subdirectory the
// caller may open, and, as NameOnly entries, every restricted subdirectory
// the caller may manage but not open. SpiceDB answers one check on the
// directory and, when it has restricted subdirectories, one bulk check of
// open and manage on each.
func (s *Service) DirectoryPage(ctx context.Context, caller, directoryID string, page Page, opts ListOptions) (Listing, error) {
	size, after, err := page.resolve(directoryList, directoryID)
	if err != nil {
		return Listing{}, err
	}
	if !opts.SkipOpenCheck {
		open, err := s.authority.Evaluate(ctx, opts.Freshness, question(caller, "open", directoryID))
		if err != nil {
			return Listing{}, fmt.Errorf("lists: directory page %s: open: %w: %w", directoryID, ErrUnanswered, err)
		}
		if !open {
			return Listing{}, ErrNotFound
		}
	}
	restricted, err := s.store.restrictedChildren(ctx, s.db, directoryID)
	if err != nil {
		return Listing{}, fmt.Errorf("lists: directory page %s: %w", directoryID, err)
	}
	opened, nameOnly, err := s.sortRestricted(ctx, opts.Freshness, caller, restricted)
	if err != nil {
		return Listing{}, fmt.Errorf("lists: directory page %s: %w", directoryID, err)
	}
	c, err := s.store.directoryPage(ctx, s.db, directoryID, opened, nameOnly, size, after)
	if errors.As(err, new(*query.CursorError)) {
		return Listing{}, ErrCursor
	}
	if err != nil {
		return Listing{}, fmt.Errorf("lists: directory page %s: %w", directoryID, err)
	}
	return Listing{Entries: c.Items, Next: encodeCursor(directoryList, directoryID, c.Next), Total: c.Total}, nil
}

func (s *Service) sortRestricted(ctx context.Context, freshness access.Freshness, caller string, ids []string) (opened, nameOnly []string, err error) {
	opened, nameOnly = []string{}, []string{}
	if len(ids) == 0 {
		return opened, nameOnly, nil
	}
	evaluations := make([]access.Evaluation, 0, 2*len(ids))
	for _, id := range ids {
		evaluations = append(evaluations, question(caller, "open", id), question(caller, "manage", id))
	}
	allowed, err := s.authority.Evaluations(ctx, freshness, evaluations)
	if err != nil {
		return nil, nil, fmt.Errorf("open and manage on %d restricted subdirectories: %w: %w", len(ids), ErrUnanswered, err)
	}
	for i, id := range ids {
		switch {
		case allowed[2*i]:
			opened = append(opened, id)
		case allowed[2*i+1]:
			nameOnly = append(nameOnly, id)
		}
	}
	return opened, nameOnly, nil
}

func user(id string) access.Subject {
	return access.Subject{Type: "user", ID: id}
}

func question(caller, permission, directoryID string) access.Evaluation {
	return access.Evaluation{
		Subject:  user(caller),
		Action:   access.Action{Name: permission},
		Resource: access.Resource{Type: string(KindDirectory), ID: directoryID},
	}
}

const sharedList = "shared"

// SharedWithMe returns one page of the items the user caller holds a grant
// on, directly or through nested groups, each once, ordered by name, then
// kind, then id: every active directory and available file on which
// SpiceDB answers granted. SpiceDB answers one lookup of granted on each of
// directory and file, followed in pages of the authority's
// Limits.MaxSearch. A caller who holds exactly opts.MaxGrants grants, in
// directories alone or in both, lists whole; one who holds more is
// ErrTooManyGrants, once a page takes the count past the cap.
func (s *Service) SharedWithMe(ctx context.Context, caller string, page Page, opts ListOptions) (Listing, error) {
	size, after, err := page.resolve(sharedList, caller)
	if err != nil {
		return Listing{}, err
	}
	directories, files, err := s.granted(ctx, caller, opts)
	if err != nil {
		return Listing{}, refusedOr(err, "shared with "+caller)
	}
	c, err := s.store.sharedWithMe(ctx, s.db, directories, files, size, after)
	if errors.As(err, new(*query.CursorError)) {
		return Listing{}, ErrCursor
	}
	if err != nil {
		return Listing{}, fmt.Errorf("lists: shared with %s: %w", caller, err)
	}
	return Listing{Entries: c.Items, Next: encodeCursor(sharedList, caller, c.Next), Total: c.Total}, nil
}

const searchList = "search"

var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Search returns one page of the items the user caller may view whose
// names contain term, matched literally and case-insensitively, ordered by
// name, then kind, then id. The empty term matches every name. The page
// holds every active directory and available file the caller may open,
// found by expanding the directories SpiceDB answers granted on down the
// tree, stopping at each restricted directory not itself granted, beside
// the files it answers granted on; and, as NameOnly entries, every
// restricted directory beneath one SpiceDB answers owned on that the
// caller may not open. SpiceDB answers one lookup of granted on each of
// directory and file and one of owned on directory, each followed in
// pages of the authority's Limits.MaxSearch. It is ErrTooManyGrants, once a
// page takes the count past the cap, when either the granted items or the
// owned directories number more than opts.MaxGrants.
func (s *Service) Search(ctx context.Context, caller, term string, page Page, opts ListOptions) (Listing, error) {
	of := searchOf(caller, term)
	size, after, err := page.resolve(searchList, of)
	if err != nil {
		return Listing{}, err
	}
	directories, files, err := s.granted(ctx, caller, opts)
	if err != nil {
		return Listing{}, refusedOr(err, "search for "+caller)
	}
	owned, err := s.gather(ctx, caller, "owned", KindDirectory, opts, opts.maxGrants())
	if err != nil {
		return Listing{}, refusedOr(err, "search for "+caller)
	}
	pattern := "%" + likeEscape.Replace(term) + "%"
	c, err := s.store.search(ctx, s.db, pattern, directories, files, owned, size, after)
	if errors.As(err, new(*query.CursorError)) {
		return Listing{}, ErrCursor
	}
	if err != nil {
		return Listing{}, fmt.Errorf("lists: search for %s: %w", caller, err)
	}
	return Listing{Entries: c.Items, Next: encodeCursor(searchList, of, c.Next), Total: c.Total}, nil
}

func searchOf(caller, term string) string {
	return strconv.Quote(caller) + strconv.Quote(term)
}

func refusedOr(err error, list string) error {
	if errors.Is(err, ErrTooManyGrants) {
		return err
	}
	return fmt.Errorf("lists: %s: %w", list, err)
}

func (s *Service) granted(ctx context.Context, caller string, opts ListOptions) (directories, files []string, err error) {
	most := opts.maxGrants()
	if directories, err = s.gather(ctx, caller, "granted", KindDirectory, opts, most); err != nil {
		return nil, nil, err
	}
	if files, err = s.gather(ctx, caller, "granted", KindFile, opts, most-len(directories)); err != nil {
		return nil, nil, err
	}
	return directories, files, nil
}

func (s *Service) gather(ctx context.Context, caller, permission string, kind Kind, opts ListOptions, most int) ([]string, error) {
	search := access.Search{
		Subject:      user(caller),
		Action:       access.Action{Name: permission},
		ResourceType: string(kind),
		Limit:        s.authority.Limits().MaxSearch,
	}
	ids, err := s.authority.Gather(ctx, opts.Freshness, search, max(most, 1))
	if errors.Is(err, access.ErrOverCap) {
		return nil, ErrTooManyGrants
	}
	if err != nil {
		return nil, fmt.Errorf("%s on %s: %w: %w", permission, kind, ErrUnanswered, err)
	}
	if len(ids) > most {
		return nil, ErrTooManyGrants
	}
	return ids, nil
}

func (p Page) resolve(list, of string) (int, query.Cursor, error) {
	size := p.Size
	switch {
	case size == 0:
		size = DefaultPageSize
	case size < 0 || size > MaxPageSize:
		return 0, "", ErrPageSize
	}
	after, err := p.After.decode(list, of)
	return size, after, err
}
