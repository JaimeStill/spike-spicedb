// Command measure loads the dataset's default 100,000-item tree through
// blobfs and SpiceDB, times SpiceDB's lookups and each list for every named
// reader and the root's viewer, and prints the results table and the
// verdict on whether the lists hold at that size. It exits 1 when the
// verdict fails or on an error. It reads the DATABASE_DSN, SPICEDB_ENDPOINT,
// and SPICEDB_KEY variables, which scripts/measure.sh sets; run it through
// `mise run measure`.
//
// The package is the process entrypoint and nothing else: main.go derives the
// signal context, makes one call into the composition root, internal/measure,
// and exits with the code it returns.
package main
