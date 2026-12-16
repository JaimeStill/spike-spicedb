// Package integration holds the integration suite, which runs behind the
// integration build tag against a running SpiceDB and the PostgreSQL that
// holds the tree. Its own writes, checks, and reads of relationships go
// through authzed-go, apart from the code under test, which reaches SpiceDB
// only through go-access's SpiceDB provider:
//
//   - the depth tests check every operation's permission at 32 directory
//     levels and 10 nested groups, measure where a check exceeds SpiceDB's
//     default dispatch depth of 50, and record how a shallow grant answers
//     beside a group chain that is too deep.
//   - the change tests restrict and unrestrict a directory, move an item in
//     one write and show the leak of an access_parent left behind, stop
//     restrict, unrestrict, and move partway, grant and revoke, and delete a
//     file, a directory, a user, and a group; each checks who is allowed and
//     refused before and after its writes.
//   - the dataset test loads one seed's dataset twice, 2,000 items with named
//     readers of 1, 10, 100, and 1,000 grants, and checks that the second
//     load touches what the first imported, that PostgreSQL records each
//     restricted directory, and that the root's viewer is refused in each
//     and allowed where nothing above is restricted. Its first load is the
//     one every test of the dataset shares.
//   - the list test walks every page, three entries to a page, of every
//     directory of the dataset that each named reader, the root's viewer,
//     the root's owner, and an owner above a restricted directory may open,
//     and compares the entries and totals with SpiceDB's own bulk checks of
//     open and manage on every child; every other directory is refused as
//     not found. It counts SpiceDB's calls on each page, refuses one
//     directory's cursor on another, and polls a page without a token until
//     it agrees. It runs before the parallel tests, so the root holds the
//     dataset's directories alone.
//   - the shared with me test walks every page of what is shared with each
//     named reader, the root's viewer, and a caller with no grants, and
//     compares the entries and totals with SpiceDB's own bulk checks of
//     granted on every item. It counts SpiceDB's lookups on each page, lists
//     or refuses a reader at and below the cap on its grants, follows a
//     lookup along its cursor, refuses a cursor from another list or caller,
//     and polls a list without a token until it agrees.
//   - the search test walks every page of several terms' matches for the same
//     callers, the root's owner, and an owner above a restricted directory,
//     and compares them with SpiceDB's own bulk checks of open and manage on
//     every item whose name holds the term. It counts SpiceDB's calls on each
//     page, matches a term's wildcards literally, refuses a cap below the
//     grants and a cursor from another search, and polls a search without a
//     token until it agrees.
//   - the large directory test lists a directory with more restricted
//     children than one bulk check takes, two checks each, for an owner above
//     them, who sees those it may not open by name alone, and for a viewer
//     above them, from whom those are hidden.
//   - the restriction tests restrict and unrestrict a directory through the
//     changes package, each in a database of its own. They observe both
//     stores before each SpiceDB write and the events in the outbox, repeat a
//     change already made, refuse the root and a missing directory, fail the
//     SpiceDB write, and delete the directory before the apply.
//   - the stall tests hold an unrestrict after its commit, or inside its
//     SpiceDB write, while a restrict of the same directory runs, and check
//     that the directory ends closed. The same stalls, with each request
//     writing the change it recorded, leave it open.
//   - the relay tests run the relay one pass at a time over changes recorded
//     in one order and committed in the other, an earlier change replayed
//     after a later one, a restrict racing an unrestrict, SpiceDB unreachable
//     for the request, and a timed-out write that lands after a newer one.
//     Each case has a counterpart without what protects it: the recorded
//     change applied, no relay pass, or no wait before the relay applies. They
//     also check that only an event that doesn't decode is quarantined, and
//     that a pool of two connections is enough.
//   - the service tests run the service's composition root, each over a
//     database of its own that the service migrates, and drive it over HTTP.
//     They compare what five callers may open and list in one tree, inside
//     and outside a restricted directory, revoke a grant and open the item at
//     once, look for items that are missing, pending, or being deleted, and
//     cut the service off from SpiceDB. They also fail each startup step and
//     check that the service names it and never listens.
//   - the service access tests list who has access to directories and files over
//     HTTP, inheriting, restricted, and beneath one restriction or two, and
//     compare each list with SpiceDB's own checks of open and manage. They
//     refuse callers who may not share, walk a list at every page size, and list
//     again right after each grant and revoke. Between two pages they take the
//     caller's access away, move and restrict directories, and revoke a grant.
//   - the service grant tests grant and revoke over HTTP, allowed and refused, on
//     directories, files, and the root, and compare SpiceDB's roles and the
//     access log after each change. They leave an imported grant alone and then
//     change it, have an owner above a restricted directory grant itself access,
//     and apply every kind of holder id the service takes. They change an item
//     between a grant's check and its commit, cut the service off from SpiceDB
//     during a grant and a revoke, stall a grant while its revoke commits, land
//     a timed-out grant after its revoke, and race two removals of the root's
//     owners. Each of those but the outage has a counterpart without what
//     protects it.
//   - the service group tests create, rename, and list groups over HTTP, and
//     add, remove, and list their members, allowed and refused, and compare
//     SpiceDB's memberships and the access log after each change. They check
//     that a member opens what its group was granted, leave an imported member
//     alone and then remove it, walk both lists at every page size, and cut the
//     service off from SpiceDB before a check and during an add and a removal.
//     Each of those is for a user and for a group. They land a timed-out add
//     after its removal, and delete a group while a grant to it, or an add or a
//     removal that names it, commits. Those two have a counterpart without what
//     protects them.
//   - the service nesting tests put groups in groups over HTTP and take them
//     out. A person in the innermost of ten opens what the outermost was
//     granted. They refuse a group inside itself and an 11th in a chain,
//     wherever the new link goes and by whatever path, count groups that share
//     many groups, refuse a group the service doesn't know, and take out
//     imported ones. They race two adds that together pass the cap, two that
//     make a cycle, and a removal with the add of its link, each with a
//     counterpart without the lock. They keep a removal from SpiceDB, nest the
//     groups the other way or into full chains, and check who is answered
//     before and after the relay applies it.
//   - the service group delete tests delete groups over HTTP with members,
//     grants, nestings, and imported relationships of each, and check that
//     SpiceDB then names the group nowhere, that its members lose what it gave,
//     and that its name is free and the access log as it was. They cut the
//     service off from SpiceDB before a delete's check and between its commit
//     and its clearing, nest groups in a cycle through a group not yet cleared,
//     hold an apply in its SpiceDB write as its group is deleted, hold the
//     delete before its commit as each other change meets it, replay a deleted
//     group's events, and land a timed-out grant after the delete. Each of those
//     but the cuts and the cycle has a counterpart without what protects it.
//     They run the groups' sweeper on a pool of two connections, with one group
//     refused, and with SpiceDB cut off.
//   - the service create tests create directories and files over HTTP, allowed
//     and refused, in inheriting and restricted directories, and compare what
//     each reader, editor, and owner may do with the new item. They check that
//     the create writes no grant, refuse a taken name, and cut the service off
//     from SpiceDB before a create's check and between its check and its
//     SpiceDB write. They create down to the level limit, at its default and at
//     a lower setting, create beside a move that hasn't committed, and refuse a
//     create's event to show that no item stays without one.
//   - the service move tests rename and move directories, restricted ones
//     included, and files over HTTP, allowed and refused, and compare what each
//     reader, editor, and owner of either place may do with the item before and
//     after. They count the SpiceDB writes and the events of a rename, which are
//     none. They cut the service off from SpiceDB before a check and between a
//     move's check and its SpiceDB write, and replay a create's or an earlier
//     move's event after later moves. They move a subtree to the level limit and
//     past it, and race a move with a create and with another move there. The
//     replay and the races each have a counterpart without what protects them.
//   - the service delete tests delete files over HTTP, allowed and refused, and
//     check that SpiceDB names nothing that was deleted, that the name is free
//     at once, and that the access log stays as it was. They read every list
//     between a delete and its cleanup, change or delete the file or directory
//     between a delete's check and its commit, and send two deletes of one at
//     once, with a counterpart that takes blobfs's answer alone. They cut the
//     service off from SpiceDB before a delete's check, and between its check
//     and its cleanup, which the next start's sweep finishes. One interrupts the
//     service while both sweepers' clearings are unanswered and its relay holds
//     an event.
//   - the service directory delete tests delete a directory that holds a
//     restricted one over HTTP, allowed and refused, and check the order its
//     sweep clears in, that SpiceDB then names nothing that was deleted, and that
//     the name is free last. They read every list and try every operation on each
//     item beneath it before the sweep, and delete it between the check and the
//     commit of a change beneath it. They race its delete with a create in it, a
//     move into it, and a file's rename to a taken name, each with a counterpart
//     without what protects it, and cut SpiceDB off during its sweep.
//   - the delete tests hold an apply in its SpiceDB write as its file is
//     deleted, and replay the events of a file and a directory being deleted,
//     before and after the row goes. Each has a counterpart without what
//     protects it. They run the sweeper over files and a directory left half
//     deleted, on a pool of three connections, with SpiceDB cut off, and with
//     one file refused, and run it and the groups' beside those of another
//     instance.
//   - the service change tests restrict and unrestrict directories over HTTP,
//     allowed and refused, and cut the service off from SpiceDB before a
//     change's check, when nothing is recorded, and between its check and its
//     SpiceDB write, when the relay applies it later. One runs the built
//     program, interrupts it while its relay holds an event, and checks that
//     the event is applied before the program exits.
//   - the guard tests rename, move, and mark an item for deletion between a
//     change's check and its commit, and check that the service refuses the
//     change, a create in that directory, a rename or a move of that item, and a
//     move into that directory, and that an edit waits for a change that has
//     compared versions to commit. Each has a counterpart without the guard or
//     its lock.
//
// The suite writes the schema before any test, then each test writes
// relationships of its own, under UUIDs no other test uses, and checks at
// least as fresh as its write. The service tests write theirs through
// go-access, and the service writes the same schema again as it starts. The
// tests that write the tree add directories under the root with names no other
// test uses.
//
// `mise run test:integration` starts a stack of the suite's own and sets
// the variables that package settings reads to reach it.
package integration
