# The access model as tested

This page records the access model that [schema/schema.zed][schema] expresses: its types and
permissions, the rules they give, the order of the writes for each change, and how deep a check can
reach. Each entry is marked:

- **Documented**: SpiceDB's or zed's source says so, at the link.
- **Observed**: the [assertions][assertions], which `mise run check` validates, or a named test of
  the [integration suite](../integration), which `mise run test:integration` runs against SpiceDB
  v1.58.0. The suite's figures are from its run on 2026-12-15.

## Types, relations, and permissions

- A `user` is a person. A `group` has one relation, `member`, which holds users and the members of
  other groups, so groups nest.
- A `directory` has two links to the directory above it. `parent` is always there. `access_parent`
  names the same directory, and is present only when the directory inherits access; a directory
  without it is restricted. A `file` has `parent` alone, so a file can't be restricted. The root
  directory has neither.
- A directory and a file each have three grants, `owner`, `editor`, and `viewer`, each held by a
  user or by a group's members. `granted` is any of the three on the item itself.
- `owned` is `owner` alone on the item itself. Search looks up `owned`, never the `owner` relation,
  to find the directories a caller owns, and beneath them shows by name only the restricted
  directories the caller can't open. **Observed:** in the assertions, `owned` is allowed to an
  owner, direct or through a group, and refused to editors and viewers, and to owners above the
  item, who manage it but don't own it.
- Three base permissions decide everything. `view` is any grant on the item, or `view` through
  `access_parent` (through `parent`, for a file). `edit` is `editor` or `owner`, or `edit` through
  the same link. `manage` is `owner`, or `manage` through `parent`, which every directory and file
  has, so `manage` never stops at a restricted directory.

Each operation has a permission of its own, defined from one base permission:

| Operation | Permission | Defined from | On |
|---|---|---|---|
| Open | `open` | `view` | directories and files |
| Create inside | `create` | `edit` | directories |
| Rename | `rename` | `edit` | directories and files |
| Change contents | `change` | `edit` | directories and files |
| Share | `share` | `manage` | directories and files |
| Restrict | `restrict` | `manage` | directories |
| Unrestrict | `unrestrict` | `manage` | directories |
| Move | `move` | `manage` | directories and files |
| Delete | `delete` | `manage` | directories and files |

- **Observed:** the assertions check each operation's permission, allowed and refused, on an
  inheriting directory, a restricted one, and files in each. Each gives the answer its base
  permission gives.
- **Observed:** `TestEveryOperationAtTheCaps` checks every operation's permission on a directory 32
  levels below the root and on a file in it, for a viewer, an editor, and an owner of the root
  reached through 10 nested groups. Each answers as its base permission does.
- `administer_groups`, defined from `manage`, is the permission to create, rename, and delete groups
  and to list and change their members. Groups belong to no directory, so the service asks it on the
  root alone, and an owner of the root has it. The schema has no type for the root, so SpiceDB also
  answers it on any other directory, as it answers `manage` there. That answer means nothing, and
  the service never asks for it. **Observed:** in the assertions, it is allowed on the root to an
  owner and to an owner through a group, and refused to an editor, a viewer, and someone with no
  access there, an owner of a directory below included. `TestOnlyAnOwnerOfTheRootAdministersGroups`
  gets the same answers from the service.
- A move takes two checks: `move` on the item and `create` on the destination. The schema can't
  join them into one permission, because the destination isn't a relation of the item.

## Rules

- Access only adds. A grant on a directory reaches everything beneath it, until a restricted
  directory, which uses its own grants alone. **Observed:** in the assertions, the root's viewer
  reads `projects`, which inherits, and is refused on `payroll` and `legal`, which are restricted.
  Inside `payroll`, `audits` is restricted again: `payroll`'s viewer is refused there, and `audits`'
  own viewer reads it and is refused on `payroll`. A file grant inside `audits` gives that file
  alone.
- An owner above a restricted directory manages it and everything in it, and reads nothing in it
  until it grants itself access. **Observed:** in the assertions, the root's owner shares,
  restricts, unrestricts, moves, and deletes `payroll`, and manages everything beneath it, but can't
  open, create in, rename, or change `payroll` or the file in it, nor view anything deeper. In
  `legal`, where it granted itself `viewer`, it reads and can't edit.
- Service-wide access is a grant on the root. No role reaches inside a restricted directory except
  through a grant there. **Observed:** in the assertions, the root's viewer and editor are refused
  in `payroll` and `legal` and on what they hold, and `payroll`'s owner reads nothing in `audits`.
- A member of a group nested inside others gets what the outermost group was granted.
  **Observed:** in the assertions, a member of `engineering`, inside `staff`, inside `company`,
  reads a file granted to `company`. `TestEveryOperationAtTheCaps` does the same through 10 nested
  groups.

## The write order for each change

The service keeps its tree in PostgreSQL and its relationships in SpiceDB, and the two share no
transaction. [Package changes](../internal/changes/doc.go) runs the create, the move, the restrict,
the unrestrict, the grant, the revoke, the deletes, and the add and the removal of a group's member,
a user or another group, which [the service](service.md#changes) serves. Each commits to PostgreSQL
first. All but the deletes commit with an event that names the change, and then write SpiceDB [from
what PostgreSQL records](libraries.md#derived-relationships). A change that stops between the two
leaves SpiceDB as it was:

- **Create** commits the new item, then writes its `parent` and, for a directory, its
  `access_parent`, in one SpiceDB write. A new directory always inherits. Stopped partway, it leaves
  less access: no one can do anything with the new item.
- **Move** commits the item's new directory, then replaces its links in one SpiceDB write: it writes
  the new `parent`, and the new `access_parent` of a directory that inherits, and removes the old
  ones. Stopped partway, it leaves the old access: the readers and owners of the old place keep it,
  and those of the new place have none yet.
- **Restrict** commits the restriction, then writes `parent` and removes `access_parent` in one
  SpiceDB write. Stopped partway, it leaves more access: the readers above can still read the
  directory.
- **Unrestrict** removes the restriction, then writes `parent` and `access_parent` in one SpiceDB
  write. Stopped partway, it leaves less access: the readers above are still refused.
- **Grant** commits an entry in the access log, then writes the holder's new role on the item and
  removes its other two in one SpiceDB write. Stopped partway, it leaves the old access: the holder
  keeps the role it had, or none.
- **Revoke** commits an entry too, then removes all three roles in one SpiceDB write. Stopped
  partway, it leaves more access: the holder keeps the role it had.
- **Add a member** commits an entry in the access log, then writes `member` on the group in one
  SpiceDB write. When the member is a group, the same commit records that it is inside the other.
  Stopped partway, it leaves less access: the member hasn't what the group was granted.
- **Remove a member** commits an entry too, and for a group the end of that record, then removes
  `member`. Stopped partway, it leaves more access: the member keeps what the group was granted. A
  group's removal can also leave [a cycle or a chain past the cap](#a-removal-not-yet-applied).
- **Delete a file** commits the file as being deleted, with no event, then [clears every
  relationship that names it](libraries.md#deleting-an-item), then removes its row. Stopped partway,
  it leaves relationships in SpiceDB that give no one anything: the service reads PostgreSQL before
  every check, and there the file is gone. The sweeper finishes it from the row.
- **Delete a directory** commits the directory and everything beneath it as being deleted, with no
  event, and wakes the sweeper, which does the rest as for a file, each item before the directory
  it is in. Stopped partway, it leaves what a file's delete does, for as many items as remain.
- **Delete a group** commits the group and its nestings as gone, and that its cleanup is due, with
  no event, then [clears every relationship that names it](libraries.md#deleting-a-group). Stopped
  partway, it leaves more access: the members may keep what the group was granted. The sweeper
  finishes it from the record. Like a group's removal, it can also leave [a cycle or a chain past
  the cap](#a-removal-not-yet-applied).

A failed SpiceDB write of any change but an item's delete is an error that says the change is
recorded and not yet applied. The relay over the outbox, which runs in the service, applies it
later, once SpiceDB answers, and the sweeper finishes a group's delete. Running a restrict, an
unrestrict, a grant, a revoke, an add, or a removal again finishes it sooner; a create can't be run
again, because its name is taken, nor a move, because the item is already there.

A rename changes no relationship, so it writes nothing to SpiceDB. Neither does creating a group.

SpiceDB holds the grants and the memberships, and every decision reads them there. PostgreSQL [logs
only the changes the service makes to them](libraries.md#grants-and-the-access-log), so one written
straight to SpiceDB has no entry. It also records the groups, and [which is inside
which](libraries.md#nested-groups).

The integration suite checks the state these changes leave, finished or stopped partway:

- **Observed:** `TestTheServiceCreatesDirectoriesAndFiles` creates both kinds through the service,
  in the root, an inheriting directory, a restricted one, and a directory inside that. SpiceDB then
  holds the new item's links to its parent and nothing else, so no grant. The viewers, editors, and
  owners of the root and of the restricted directory may do with the item what they may do with the
  directory it is in.
- **Observed:** `TestTheServiceMovesDirectoriesAndFiles` moves a directory, a restricted directory,
  and a file through the service, between inheriting and restricted places. SpiceDB then links the
  item to its new directory alone, beside its own grants. The viewers, editors, and owners of every
  place may do with the item, and with a file beneath it, what the new place gives them and nothing
  from the old one. A restricted directory stays closed to all but its own viewer, and is managed by
  the owners above its new place.
- **Observed:** `TestRestrictAndUnrestrictCommitBeforeSpiceDBIsWritten` runs a restrict, then an
  unrestrict, through package changes, and reads both stores before each SpiceDB write. PostgreSQL
  already holds the change, and SpiceDB doesn't. A check at the returned token reflects it.
- **Observed:** `TestAChangeSpiceDBRefusesIsRecordedNotYetApplied` fails each change's SpiceDB
  write. After the restrict, the root's viewer still reads the directory; after the unrestrict, it
  is still refused. Running the change again brings SpiceDB in line.
- **Observed:** `TestTheRelayAppliesAChangeRecordedWhileSpiceDBWasUnreachable` runs each change
  while SpiceDB can't be reached, then one relay pass once it can. SpiceDB then matches PostgreSQL.
- **Observed:** `TestAChangeAlreadyMadeIsRecordedAndAppliedAgain` restricts a restricted directory
  whose `access_parent` was put back, and unrestricts an inheriting one whose `access_parent` was
  removed. Each corrects SpiceDB.
- **Observed:** `TestRestrictAndUnrestrict` removes a directory's `access_parent` alone. The root's
  viewer, and the root's owner's view, are refused on the directory, its subdirectory, and the file
  there, while the directory's own viewer reads and the root's owner manages. Writing the same link
  back allows them again.
- **Observed:** `TestChangesStoppedPartway` checks the state SpiceDB is in partway through each
  change. A restrict stopped before its SpiceDB write still allows the readers above, and an
  unrestrict stopped there still refuses them. A move split into two writes, and stopped after
  removing the old links, refuses the readers and the owners of both places, while the directory's
  own viewer keeps access.
- **Observed:** `TestMoveInOneWrite` checks the state a move ends in. It replaces an item's links in
  one SpiceDB write: both links of an inheriting directory, and the `parent` of a restricted
  directory and of a file. Afterward the old place's viewer and owner are refused, the new place's
  owner manages, and the new place's viewer reads the item unless it is restricted.
- **Observed:** `TestTheServiceGrantsOneRoleAndRevokesIt` gives one user each role in turn through
  the service, on the root, a directory, a restricted directory, and a file, then revokes it. After
  each change SpiceDB holds that role alone, or none, and the user can do what the role allows.
- **Observed:** `TestAddingAMemberOpensWhatTheGroupWasGranted` grants a group roles on a restricted
  directory's file and on an inheriting directory, then adds a user to it and removes it through the
  service. After each change the user may open what the group was granted, or nothing.
- **Observed:** `TestAPersonInTheInnermostGroupOpensWhatTheOutermostWasGranted` puts a user in the
  innermost of 10 groups that the service nested, and grants roles to the outermost. The user opens
  what they reach, loses it when a link in the middle is removed, and has it back once the link is
  added again.
- **Observed:** `TestTheServiceDeletesAGroupWithEverythingThatNamesIt` deletes a group that has a
  member, an imported member, a group inside it, grants on a directory and a file, and a place in
  another group, some of each imported. No one opens what it gave, SpiceDB names it nowhere, and
  another group's member keeps the directory.
- **Observed:** `TestAnOwnerAboveARestrictedDirectoryGrantsItselfAccess` has the root's owner,
  refused on a restricted directory and on what it holds, grant itself `viewer` there and open them.
- **Observed:** `TestGrantAndRevokeAtTheNextCheck` grants and revokes on a directory and a file, to
  a user and to a group's members. Each takes effect at the next check that carries the write's
  token.
- **Observed:** `TestDeletionLeavesNoAccess` removes the relationships of a file, then of a
  directory with its children's links to it: every operation on them is refused to everyone, and the
  files beneath lose what they inherited. Removing a user's grants and memberships refuses it
  everywhere it was allowed. A group stopped after its members are removed refuses its members,
  nested ones included, and once its grants are removed, a user added under its ID gets nothing.

When the stores disagree, PostgreSQL decides where an item is and whether a directory is restricted.
`parent` and `access_parent` are derived from it. It also decides what a holder has on an item, and
who is in a group, once the service has changed that grant or that membership. For a grant and a
user it goes by the access log, and for a group in a group by its record of nested groups. A group
that it records as deleted has no grants and no members, whatever the log holds. Where the service
changed nothing, SpiceDB decides.

One leftover `access_parent` leaks access. **Observed:** `TestMoveLeavingTheOldAccessParentLeaks`
moves a directory by replacing its `parent` and adding the new `access_parent`, and leaves the old
one. The old place's viewer still reads the directory, beside the new place's viewer, while the old
place's owner can no longer manage it. Removing the leftover link closes it. SpiceDB accepted an
`access_parent` that differs from `parent`: the schema can't require them to match, so only writing
both links together, in a create and in a move, keeps them matched.

## Depth

A level is a directory below the root, which is level 0. A chain is the levels between a grant and
the item checked, or the groups nested between a grant and its member.

- **Documented:** SpiceDB stops a check at 50 dispatch steps by default, set by
  `--dispatch-max-depth` ([serve.go][serve]).
- **Observed:** `TestDepthBoundaryOfViewingAFile` grants `viewer` on the root and checks `view` on a
  file in the deepest directory, adding one level or one group at a time. Each level costs 1 step,
  each group 1, and viewing a file 4 more, so levels plus groups reach 46. The boundary is 46 in all
  four scans:

  | Scan | Allowed up to | Levels plus groups |
  |---|---|---|
  | levels, with 1 group | 45 levels | 46 |
  | levels, with 10 groups | 36 levels | 46 |
  | groups, at 1 level | 45 groups | 46 |
  | groups, at 32 levels | 14 groups | 46 |

- **Observed:** past the boundary, a check fails with `FailedPrecondition` and the reason
  `ERROR_REASON_MAXIMUM_DEPTH_EXCEEDED`. It is an error, not a refusal.
- The caps are 32 levels and 10 nested groups, 42 together, 4 below the boundary. **Observed:** at
  the caps, every operation answers correctly (`TestEveryOperationAtTheCaps`).
- Package changes enforces the cap on levels when a directory is created or moved: a directory at
  level 32 holds files and no directory. A move counts the level its directory comes to and the
  deepest directory beneath it. [A setting](service.md#creating) lowers the cap. **Observed:** a
  chain created through the service stops at level 32, and at the cap a lower setting gives
  (`TestTheServiceRefusesA33rdLevel`, `TestTheServiceTakesALowerLevelLimit`). A directory with two
  levels beneath it moves to level 30 and not to level 31
  (`TestAMoveCountsWhatItsDirectoryHoldsAgainstTheLevelLimit`).
- Package changes enforces the cap on groups when a group is added to another. It counts the groups
  in the longest chain the new link would be part of, above and below it, and refuses an 11th. It
  also refuses a group inside itself, directly or through others. **Observed:** through the service,
  an 11th is refused wherever the link goes: at the top, at the bottom, between two chains, and
  where a group is reached by a long path and a short one. A link already there is taken again at
  the cap (`TestTheServiceRefusesAnEleventhNestedGroup`, `TestTheServiceRefusesAGroupInsideItself`).
- Both limits count the links PostgreSQL records. One written straight to SpiceDB isn't counted, so
  [an import records its own](libraries.md#nested-groups).
- **Documented:** `zed validate`, which the check runs, stops a check at 25 steps
  ([assertions.go][zed-depth]), so depth is tested only in the integration suite. zed 1.2.1 embeds
  a SpiceDB from just after v1.56.0 ([go.mod][zed-mod]), while the stack runs v1.58.0.

## What the depth test observed

- **Observed:** `TestDepthErrors` checks a user outside a chain too deep, 32 levels and 20 groups,
  and a user outside two groups that contain each other. Both get the depth error, not a refusal.
- **Observed:** `TestShallowGrantBesideAChainTooDeep` gives a user a direct `viewer` grant on a
  directory that also holds a grant through 60 nested groups. Before its own grant, the user gets
  the depth error there. With it, the user was allowed in 200 of 200 checks, each on a fresh tree,
  and in 200 of 200 on one tree with one token: 0 refused, 0 errors.
- **Documented:** SpiceDB v1.58.0 answers a union, such as `view`'s grants, with the first of its
  branches to decide: an error, or a branch that allows ([check.go][union]). A depth error beside a
  valid shallow grant is possible, so the 400 allowed checks are evidence, not a guarantee.

## A removal not yet applied

**Open:** PostgreSQL can allow a nesting that SpiceDB, for a while, can't evaluate. Take a group B
inside a group A. B is removed from A, and the SpiceDB write fails. A is then added to B. PostgreSQL
holds one link and no cycle, but SpiceDB holds both links until the relay applies the removal.

- **Observed:** while SpiceDB holds that cycle, nobody gains more than the two links give, but some
  requests fail (`TestAGroupsRemovalNotYetAppliedCanLeaveACycleInSpiceDB`). On what A is
  granted, a caller who would be refused gets the depth error, which the service answers with a 503.
  A member of either group got in on 200 of 200 tries, though, as for a chain too deep, that isn't a
  guarantee. Its `shared` list and its search can be 503. Items that neither group reaches answer as
  before.
- **Observed:** once the relay applies the removal, each caller gets the answer PostgreSQL's record
  gives. An apply makes no check, so the cycle can't stop it.
- The same can leave a chain past the cap, because one such link can join two full chains into 20
  groups. By [the boundary](#depth), that answers down to 26 levels, and is the depth error below.
  **Observed:** one level down, a person at the bottom of the 20 still has what the top was granted,
  until the relay applies the removal
  (`TestAGroupsRemovalNotYetAppliedCanLeaveAChainPastTheCapInSpiceDB`).
- It lasts until the relay reaches the removal: at least 5 seconds after it was recorded, and longer
  if an event before it is failing. Repeating the removal ends it as soon as SpiceDB answers.
- A group's delete that SpiceDB missed has the same effect, until the sweeper finishes it. Take a
  group between two others, and delete it: the inner one can then hold the outer, while SpiceDB
  still holds both links of the deleted group. **Observed:** a caller who would be refused then gets
  a 503, and the 404 is back once the sweeper is done
  (`TestAGroupsDeleteNotYetClearedCanLeaveACycleInSpiceDB`).
- It isn't prevented. An add would have to wait for every earlier removal to be applied, so one
  that fails would stop all nesting.

[schema]: ../schema/schema.zed
[assertions]: ../schema/assertions.yaml
[serve]: https://github.com/authzed/spicedb/blob/v1.58.0/pkg/cmd/serve.go#L165
[zed-depth]: https://github.com/authzed/spicedb/blob/bb9e61b5f956/pkg/development/assertions.go#L14
[zed-mod]: https://github.com/authzed/zed/blob/v1.2.1/go.mod#L20
[union]: https://github.com/authzed/spicedb/blob/v1.58.0/internal/graph/check.go#L1100-L1148
