package lists

import (
	"encoding/base64"
	"encoding/json"

	"github.com/standards-lab/sqlate/query"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const (
	// DefaultPageSize is how many entries a page holds when Page.Size is 0.
	DefaultPageSize = 50
	// MaxPageSize is the most entries a page holds.
	MaxPageSize = 1_000
	// DefaultMaxGrants is the most grants SharedWithMe and Search take when
	// ListOptions.MaxGrants is 0.
	DefaultMaxGrants = 10_000
)

// Kind is what an entry is: a directory or a file.
type Kind string

const (
	// KindDirectory is a directory's entry.
	KindDirectory Kind = "directory"
	// KindFile is a file's entry.
	KindFile Kind = "file"
)

// Entry is one item of a list. A NameOnly entry is a restricted directory
// the caller may manage but not open, so it carries its id, name, and kind
// alone.
type Entry struct {
	ID       string
	Name     string
	Kind     Kind
	NameOnly bool
}

// Page asks for one page of a list: Size entries, at most MaxPageSize, or
// DefaultPageSize when Size is 0, after the position After names. The
// zero After asks for the first page.
type Page struct {
	Size  int
	After Cursor
}

// Listing is one page of a list: its entries in the list's order, the
// cursor that continues past them, empty on the last page, and Total, the
// exact count of the entries the caller may see in the whole list.
type Listing struct {
	Entries []Entry
	Next    Cursor
	Total   int
}

// ListOptions configures one list request. The zero value selects every
// default.
type ListOptions struct {
	// Freshness is the freshness every answer from the access authority
	// carries. The default is access.Fastest.
	Freshness access.Freshness
	// SkipOpenCheck tells DirectoryPage that its caller has already checked
	// open on the directory, so it doesn't check again. The default checks.
	SkipOpenCheck bool
	// MaxGrants is the most grants SharedWithMe and Search take, and the
	// most owned directories Search takes, each counted apart; a caller with
	// more is ErrTooManyGrants. The default, 0 or below, is
	// DefaultMaxGrants.
	MaxGrants int
}

func (o ListOptions) maxGrants() int {
	if o.MaxGrants < 1 {
		return DefaultMaxGrants
	}
	return o.MaxGrants
}

// Cursor is an opaque position in one list, issued as Listing.Next and
// accepted back only by the same list of the same directory, caller, or
// caller and search term.
type Cursor string

type cursorBody struct {
	List  string       `json:"l"`
	Query string       `json:"q"`
	After query.Cursor `json:"a"`
}

func encodeCursor(list, of string, after query.Cursor) Cursor {
	if after == "" {
		return ""
	}
	body, err := json.Marshal(cursorBody{List: list, Query: of, After: after})
	if err != nil {
		panic(err)
	}
	return Cursor(base64.RawURLEncoding.EncodeToString(body))
}

func (c Cursor) decode(list, of string) (query.Cursor, error) {
	if c == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(string(c))
	if err != nil {
		return "", ErrCursor
	}
	var body cursorBody
	if err := json.Unmarshal(raw, &body); err != nil || body.After == "" {
		return "", ErrCursor
	}
	if body.List != list || body.Query != of {
		return "", ErrCursor
	}
	return body.After, nil
}
