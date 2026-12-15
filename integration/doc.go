// Package integration holds the integration suite, which runs behind the
// integration build tag against a running SpiceDB, through authzed-go:
//
//   - the depth tests check every operation's permission at 32 directory
//     levels and 10 nested groups, measure where a check exceeds SpiceDB's
//     default dispatch depth of 50, and record how a shallow grant answers
//     beside a group chain that is too deep.
//
// The suite writes the schema once, then each test writes relationships of
// its own, under UUIDs no other test uses, and checks at least as fresh as
// its write. SPICEDB_ENDPOINT and SPICEDB_KEY name the SpiceDB;
// `mise run test:integration` starts one of the suite's own and sets them.
package integration
