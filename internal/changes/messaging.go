package changes

import (
	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
)

// Recorder writes a change's event through its sink, in the transaction that
// makes the change.
type Recorder = event.Recorder[*sqlate.Tx]

var (
	directoryChanged = event.Define[accesspg.Change]("spike.directory.changed")
	fileChanged      = event.Define[accesspg.Change]("spike.file.changed")
	grantChanged     = event.Define[accesspg.Change]("spike.grant.changed")
	memberChanged    = event.Define[accesspg.Change]("spike.membership.changed")
)

func raiseChanged(q *event.Queue, change accesspg.Change) {
	changed := directoryChanged
	switch {
	case change.Item.Type == group:
		changed = memberChanged
	case change.Subject != (access.Subject{}):
		changed = grantChanged
	case change.Item.Type == file:
		changed = fileChanged
	}
	changed.Raise(q, change.Item.ID, change, event.RaiseOptions{})
}
