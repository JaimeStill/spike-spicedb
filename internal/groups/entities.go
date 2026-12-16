package groups

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/sqlate/query"
)

// MaxNameLength is the most characters a group's name has.
const MaxNameLength = 255

// MaxChain is the most groups in one chain, each directly inside the next.
// SpiceDB answers every check at it and at the level limit together. See
// docs/ontology.md
const MaxChain = 10

// Group is a group's record.
type Group struct {
	// ID is the UUID the service made for the group, which is its id in the
	// access engine too.
	ID string `json:"id"`

	// Name is what people know the group by. No other group has it.
	Name string `json:"name"`
}

// Page asks for one page of the groups.
type Page struct {
	// Size is the most groups the page holds, at least 1.
	Size int

	// After is the position the page continues from; empty asks for the first
	// page.
	After Cursor
}

// Listing is one page of the groups, ordered by name, byte by byte.
type Listing struct {
	Groups []Group

	// Next continues past the page; empty means no group follows.
	Next Cursor

	// Total is the exact count of every group.
	Total int
}

// SweepOptions are what one [Service.Sweep] does. Every field is required.
type SweepOptions struct {
	// Batch is the most groups the pass forgets.
	Batch int

	// Age is how long ago a group must have been deleted for the pass to take
	// it. A write to the access engine that timed out before the delete can land
	// until then, and the pass removes it.
	Age time.Duration

	// Clear removes everything the access engine holds about the group with id,
	// and runs before the group is forgotten. After an error the group stays for
	// a later pass, so Clear must be safe to repeat.
	Clear func(ctx context.Context, id string) error
}

// Cursor is an opaque position in the list of groups, issued as Listing.Next.
type Cursor = query.Cursor

// ValidateName refuses, with a [NameError], a name that is empty, isn't UTF-8,
// is longer than [MaxNameLength], holds a control character, or begins or ends
// with white space. It judges the name in Unicode's composed form (NFC), which
// is the form the record keeps, so two spellings of one name are the same name.
// Names that differ in case are different.
func ValidateName(name string) error {
	name = blobfs.NormalizeName(name)
	switch {
	case name == "":
		return &NameError{Reason: "must not be empty"}
	case !utf8.ValidString(name):
		return &NameError{Reason: "must be valid UTF-8"}
	case strings.ContainsFunc(name, unicode.IsControl):
		return &NameError{Reason: "must not contain control characters"}
	case strings.TrimSpace(name) != name:
		return &NameError{Reason: "must not begin or end with white space"}
	case utf8.RuneCountInString(name) > MaxNameLength:
		return &NameError{Reason: fmt.Sprintf("must be at most %d characters", MaxNameLength)}
	}
	return nil
}
