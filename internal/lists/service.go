package lists

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"github.com/standards-lab/sqlate"
	"github.com/standards-lab/sqlate/query"

	"github.com/JaimeStill/spike-spicedb/internal/access"
)

// Authority is the access authority a list asks about the caller.
type Authority interface {
	Allowed(ctx context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) (bool, error)
	AllowedAmong(ctx context.Context, freshness *v1.ZedToken, items []*v1.CheckBulkPermissionsRequestItem) ([]bool, error)
	Lookup(ctx context.Context, freshness *v1.ZedToken, subject *v1.SubjectReference, permission, resourceType string, page access.LookupPage) (access.Found, error)
}

// Service builds the lists from the caller's answers from an Authority and
// the tree it reads through a session. Its methods are safe for concurrent
// use.
type Service struct {
	db        sqlate.Session
	authority Authority
	store     *store
}

// New returns the Service that reads the tree through db and asks
// authority, and panics when either is nil. It compiles the statements and
// reaches neither store; Verify checks the statements against the schema.
func New(db sqlate.Session, authority Authority) (*Service, error) {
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
// ErrNotFound unless the caller may open the directory. The page holds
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
	user := access.User(caller)
	open, err := s.authority.Allowed(ctx, opts.Freshness, user, "open", access.Object("directory", directoryID))
	if err != nil {
		return Listing{}, fmt.Errorf("lists: directory page %s: open: %w", directoryID, err)
	}
	if !open {
		return Listing{}, ErrNotFound
	}
	restricted, err := s.store.restrictedChildren(ctx, s.db, directoryID)
	if err != nil {
		return Listing{}, fmt.Errorf("lists: directory page %s: %w", directoryID, err)
	}
	opened, nameOnly, err := s.sortRestricted(ctx, opts.Freshness, user, restricted)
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

func (s *Service) sortRestricted(ctx context.Context, freshness *v1.ZedToken, user *v1.SubjectReference, ids []string) (opened, nameOnly []string, err error) {
	opened, nameOnly = []string{}, []string{}
	if len(ids) == 0 {
		return opened, nameOnly, nil
	}
	items := make([]*v1.CheckBulkPermissionsRequestItem, 0, 2*len(ids))
	for _, id := range ids {
		directory := access.Object("directory", id)
		items = append(items,
			&v1.CheckBulkPermissionsRequestItem{Resource: directory, Permission: "open", Subject: user},
			&v1.CheckBulkPermissionsRequestItem{Resource: directory, Permission: "manage", Subject: user})
	}
	allowed, err := s.authority.AllowedAmong(ctx, freshness, items)
	if err != nil {
		return nil, nil, fmt.Errorf("open and manage on %d restricted subdirectories: %w", len(ids), err)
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

const sharedList = "shared"

// SharedWithMe returns one page of the items the user caller holds a grant
// on, directly or through nested groups, each once, ordered by name, then
// kind, then id: every active directory and available file on which
// SpiceDB answers granted. SpiceDB answers one lookup of granted on each of
// directory and file, followed in batches of access.LookupBatch, a limit
// that stays the same along each cursor, as SpiceDB requires. It is
// ErrTooManyGrants, once a batch takes the count past it, when the caller
// holds more grants than opts.MaxGrants.
func (s *Service) SharedWithMe(ctx context.Context, caller string, page Page, opts ListOptions) (Listing, error) {
	size, after, err := page.resolve(sharedList, caller)
	if err != nil {
		return Listing{}, err
	}
	granted, err := s.lookUp(ctx, caller, "granted", []Kind{KindDirectory, KindFile}, opts)
	if err != nil {
		return Listing{}, refusedOr(err, "shared with "+caller)
	}
	c, err := s.store.sharedWithMe(ctx, s.db, granted[KindDirectory], granted[KindFile], size, after)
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
// batches of access.LookupBatch, a limit that stays the same along each
// cursor. It is ErrTooManyGrants, once a batch takes the count past it,
// when either the granted items or the owned directories number more than
// opts.MaxGrants.
func (s *Service) Search(ctx context.Context, caller, term string, page Page, opts ListOptions) (Listing, error) {
	of := searchOf(caller, term)
	size, after, err := page.resolve(searchList, of)
	if err != nil {
		return Listing{}, err
	}
	granted, err := s.lookUp(ctx, caller, "granted", []Kind{KindDirectory, KindFile}, opts)
	if err != nil {
		return Listing{}, refusedOr(err, "search for "+caller)
	}
	owned, err := s.lookUp(ctx, caller, "owned", []Kind{KindDirectory}, opts)
	if err != nil {
		return Listing{}, refusedOr(err, "search for "+caller)
	}
	pattern := "%" + likeEscape.Replace(term) + "%"
	c, err := s.store.search(ctx, s.db, pattern, granted[KindDirectory], granted[KindFile], owned[KindDirectory], size, after)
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

func (s *Service) lookUp(ctx context.Context, caller, permission string, kinds []Kind, opts ListOptions) (map[Kind][]string, error) {
	user, limit := access.User(caller), opts.maxGrants()
	found := map[Kind][]string{}
	count := 0
	for _, kind := range kinds {
		found[kind] = []string{}
		seen := map[string]bool{}
		var after *v1.Cursor
		for {
			batch, err := s.authority.Lookup(ctx, opts.Freshness, user, permission, string(kind),
				access.LookupPage{Limit: access.LookupBatch, After: after})
			if err != nil {
				return nil, fmt.Errorf("%s on %s: %w", permission, kind, err)
			}
			for _, id := range batch.IDs {
				if !seen[id] {
					seen[id] = true
					found[kind] = append(found[kind], id)
					count++
				}
			}
			if count > limit {
				return nil, ErrTooManyGrants
			}
			if batch.Next == nil {
				break
			}
			after = batch.Next
		}
	}
	return found, nil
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
