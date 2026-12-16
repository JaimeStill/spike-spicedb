package tree

import (
	"context"
	"time"
)

// Placement is where a directory or a file is in the tree, at which version of
// the item, and whether it inherits access from there.
type Placement struct {
	// ID is the item's id as PostgreSQL writes it, which can differ in form
	// from the one it was found by.
	ID string

	// ParentID is the directory that holds it; nil for the root.
	ParentID *string

	// Name is its name in that directory.
	Name string

	// Version is the item's version, which advances when the item is moved,
	// renamed, or marked for deletion.
	Version int64

	// Deleting is whether the item is being deleted: its delete has committed,
	// and its row stays until its relationships are cleared.
	Deleting bool

	// Restricted is whether the item is recorded as restricted, which a file
	// never is.
	Restricted bool
}

// SweepOptions are what one [Service.Sweep] does. Every field is required.
type SweepOptions struct {
	// Batch is the most rows the pass removes.
	Batch int

	// Age is how long ago a file outside a directory being deleted must have
	// been written for the pass to remove it: one being deleted, or one whose
	// creation never finished. It must be longer than any creation takes.
	Age time.Duration

	// ClearFile and ClearDirectory clear what depends on the item with id, and
	// each item's runs before its row goes. After an error the row stays for a
	// later pass, so each must be safe to repeat.
	ClearFile, ClearDirectory func(ctx context.Context, id string) error
}
