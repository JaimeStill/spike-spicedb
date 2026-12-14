// Package schema holds the SpiceDB schema, the access model for a tree of
// directories and files:
//
//   - Text is the schema's source, schema.zed, embedded in the binary.
//
// assertions.yaml, beside it, holds the answers the schema must give, which
// the repository's check tests with no running service.
package schema
