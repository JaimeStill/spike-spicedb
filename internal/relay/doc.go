// Package relay wires go-messaging's outbox relay to the changes it applies,
// so a change whose request stopped or failed still reaches SpiceDB, and one
// that a late write undid is applied again:
//
//   - Relay gives each committed event to an Applier, built by New over the
//     database's pool, its outbox, and that Applier. Receive runs its passes,
//     and Reactor returns it as a lifecycle component.
//   - Applier is the event handler and its bound, go-access/postgres's
//     Applier in a running program.
//   - ErrPool refuses a pool too small for the relay.
//   - ErrTimeout refuses a deadline for each event that the Applier can
//     outlast.
//
// The composition root builds the outbox, gives its sink to the recorder the
// changes package emits through, and gives the relay the same Applier that
// package applies through:
//
//	r, err := relay.New(pool, box, applier, poll, outbox.RelayOptions{Report: report})
//	if err != nil {
//		return err
//	}
//	component := r.Reactor(reactor.Options{})
//
// See docs/libraries.md
package relay
