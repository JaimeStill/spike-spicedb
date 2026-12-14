package schema

import _ "embed"

// Text is the source of schema.zed, as SpiceDB's WriteSchema takes it.
//
//go:embed schema.zed
var Text string
