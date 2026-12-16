package sweeper

import "errors"

// ErrPool refuses a pool limited to fewer than three open connections. A pass
// holds one for its turn and one for the directory it removes while the Clearer
// takes a third, so with fewer the Clearer would wait for the pass that is
// waiting for it.
var ErrPool = errors.New("sweeper: the pool must allow at least three open connections")
