// Package dataset generates a seeded tree of directories and files with
// restricted directories, users, nested groups, and grants, and loads it
// into PostgreSQL and SpiceDB:
//
//   - New generates a Dataset from a seed and its Options.
//   - Dataset describes the tree by path, as its Directory and File
//     entries, the users, each Group with its members, each Grant to a
//     Subject, and the named readers, each a Reader.
//   - Relations names the grant relations, and MaxDepth the deepest a
//     directory may sit.
//   - Dataset.Load writes it through a tree.Service and an Importer, the
//     access engine's bulk import, configured by LoadOptions, and returns
//     Loaded, the ids blobfs gave its directories and the Imported outcome
//     of its relationships.
//
// The same seed and Options give the same Dataset: the same shape, names,
// restricted directories, users, groups, and grants. File, user, and group
// ids come from the seed; blobfs mints directory ids, so a Dataset compares
// by path. The named readers hold the counts of grants Options.Readers
// lists, and every other one's grants come through two nested groups. The
// root reader holds one grant, viewer on the root. No other grant names a
// named reader or the root.
//
// Loading the same Dataset again converges to the same state: blobfs
// ensures each directory and file, recording a restriction again changes
// nothing, and the relationships, which a bulk import refuses once any
// exists, are touched instead. A load writes PostgreSQL first, so a load
// stopped partway gives less access, never more.
package dataset
