package sweeper

import "errors"

// ErrPool refuses a pool limited to fewer open connections than a pass holds at
// once. With fewer the Clearer would wait for the pass that is waiting for it.
var ErrPool = errors.New("sweeper: the pool allows too few open connections")
