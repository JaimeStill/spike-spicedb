package changes

import (
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/sqlate"

	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
)

// Recorder writes a change's event through its sink, in the transaction that
// makes the change.
type Recorder = event.Recorder[*sqlate.Tx]

var changed = event.Define[accesspg.Change]("spike.directory.changed")

func raiseChanged(q *event.Queue, change accesspg.Change) {
	changed.Raise(q, change.Item.ID, change, event.RaiseOptions{})
}
