# spike-spicedb

This spike tests whether [SpiceDB](https://authzed.com/docs/spicedb) can decide who may do what in a
system that owns its own data, while that system stays independent of SpiceDB's client and keeps its
lists exact. [context/README.md](context/README.md) has the question and the evidence it needs.

Nothing runs yet. The first task, `foundation`, starts SpiceDB and PostgreSQL and checks one
scenario.
