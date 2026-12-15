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
//
// A State that fails on every read of an item, or returns another item's
// update, is a defect in the service. [Applier.Handle] doesn't mark it
// permanent, so a relay retries that item's event, and holds every event
// behind it, until the service is corrected.
type State func(ctx context.Context, session sqlate.Session, item access.Resource) ([]access.Update, error)

// Change names an item whose record changed. It carries no new value, because
// [Applier.Apply] reads the item's record when it applies the change.
//
// Its JSON form is the data of the event [Applier.Handle] reads, so the form
// outlives the program that wrote it: an outbox may hold an event across a
// release. The members are the Go fields' names, and Left is null or an array:
//
//	{
//	  "Item": {"Type": "document", "ID": "plan"},
//	  "Left": [{
//	    "Resource": {"Type": "document", "ID": "plan"},
//	    "Relation": "folder",
//	    "Subject": {"Type": "folder", "ID": "drafts", "Relation": ""}
//	  }]
//	}
type Change struct {
	// Item is the item that changed.
	Item access.Resource

	// Left are the relationships of Item that the change ended, such as the
	// link to the parent it moved from, which the item's record no longer
	// names. One named twice counts once.
	Left []access.Relationship
}
