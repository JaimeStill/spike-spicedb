# spike-spicedb

A spike that tests whether SpiceDB can be the access authority for a system of record, behind a
provider boundary, with exact lists and no copy of its relationships. It is a `code` project run
with the marathon workflow; its goals live in the standards-lab coordinator's roadmap. Start from
`context/README.md`. `STANDARDS.md` lists the judgement calls the check can't enforce.

- **Check:** `mise run check` validates the SpiceDB schema against its assertions, then runs
  lint-context and lint-references. `foundation` adds the Go gates.
- **Currency:** `mise run currency` reports every `mise.toml` pin and every compose Dockerfile's
  base image behind its latest. `foundation` adds the Go requirements.
