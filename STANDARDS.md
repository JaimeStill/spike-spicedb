# Standards

This file lists, one line each, the judgement calls the standards-reviewer applies that
`mise run check` can't enforce. It never restates what the check enforces.

These pages in the architecture repository apply:

- `principles/comments.md`
- `principles/composition-root.md`
- `principles/minimal-footprint.md`
- `principles/rolling-currency.md`
- `principles/service-tiers.md`: the access engine is a provider behind one interface.
- `principles/validation-first.md`
- `standards/go-elemental/principles/construction-and-execution.md`
- `standards/go-elemental/principles/dependencies.md`
- `standards/go-elemental/principles/domain-files.md`
- `standards/go-elemental/principles/dsl-driven-services.md`: every `.sql` and `.zed` file.
- `standards/go-elemental/principles/lifecycle-and-context.md`
- `standards/go-elemental/principles/release-and-ci.md`: the check and currency; the spike runs no
  CI and releases nothing.
- `standards/go-elemental/principles/tests-and-docs.md`
- `standards/go-elemental/principles/topology-and-naming.md`

## The access model

- Permissions add access and never subtract it, so a missed addition gives too little access. A
  missed delete still gives too much.
- The schema names relations with nouns, and an arrow points at a permission.
- Nothing copies SpiceDB's relationships into the service's database. The one exception is the
  access log, an append-only record of the changes to grants and group memberships that no access
  decision and no list reads. Which group is inside which is PostgreSQL's own record, as the tree
  is, and SpiceDB's memberships between groups derive from it.

## Dependencies and references

- The repositories in `references.toml` are read-only: the spike reads them and never writes to them.
- Dependencies outside this repository are published versions, never a `replace` directive.
- `spike-access-model`'s decisions are evidence to consult, never requirements.
- The spike serves the `standards-lab` coordinator and never edits it.
