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
// A lock State takes through session lasts until the write has returned. So a
// State that locks the subject's record keeps the subject from being deleted
// until what the apply wrote can be cleared with it.
//
// subject is the [Change]'s. When it is not zero, State returns only what the
// record requires between item and that subject, so the write stays small
// however many subjects the item has. When it is zero, State returns only what
// the record requires of the item itself, such as its links, and leaves out
// what it requires of each subject that a Change names.
//
// A State that fails on every read of an item, or returns another item's
// update, is a defect in the service. [Applier.Handle] doesn't mark it
// permanent, so a relay retries that item's event, and holds every event
// behind it, until the service is corrected.
type State func(ctx context.Context, session sqlate.Session, item access.Resource, subject access.Subject) ([]access.Update, error)

// Change names an item whose record changed. It carries no new value, because
// [Applier.Apply] reads the item's record when it applies the change.
//
// Its JSON form is the data of the event [Applier.Handle] reads, so the form
// outlives the program that wrote it: an outbox may hold an event across a
// release. The members are the Go fields' names, Left is null or an array, and
// Subject is left out when it is zero, so an event recorded before the field
// existed reads as it did:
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

	// Subject, when not zero, narrows the change to what Item's record says of
	// one subject, such as a person's grant. The apply still takes Item's lock.
	Subject access.Subject `json:",omitzero"`
}
