package postgres

import (
	"context"

	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// State reads an item's record through session, the transaction that holds
// the item's lock, and returns a Touch for each relationship of the item that
// must exist and a Delete for each that must not. It returns none for an item
// that no longer exists. An update whose relationship is another item's is
// refused with [ErrOtherItem]. ctx carries the deadline the read shares with
// the relationship write.
type State func(ctx context.Context, session sqlate.Session, item access.Resource) ([]access.Update, error)

// Change names an item whose record changed. It carries no new value, because
// [Applier.Apply] reads the item's record when it applies the change.
type Change struct {
	// Item is the item that changed.
	Item access.Resource

	// Left are the relationships of Item that the change ended, such as the
	// link to the parent it moved from, which the item's record no longer
	// names. One named twice counts once.
	Left []access.Relationship
}
