//go:build integration

package integration_test

import (
	"slices"
	"testing"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
)

func TestRestrictAndUnrestrict(t *testing.T) {
	t.Parallel()
	reader, grantee, owner := someone("the root's viewer"), someone("the directory's viewer"), someone("the root's owner")
	root, d, sub, f := directory(newID()), directory(newID()), directory(newID()), file(newID())
	link := relate(d, "access_parent", itself(root))
	token := write(t, slices.Concat(
		inheriting(d, root), inheriting(sub, d), placed(f, sub),
		[]*v1.Relationship{
			relate(root, "viewer", reader.ref),
			relate(root, "owner", owner.ref),
			relate(d, "viewer", grantee.ref),
		})...)
	answers := func(t *testing.T, readers outcome) {
		t.Helper()
		expect(t, token, reader, "view", readers, d, sub, f)
		expect(t, token, owner, "view", readers, d, sub, f)
		expect(t, token, grantee, "view", allowed, d, sub, f)
		expect(t, token, owner, "manage", allowed, d, sub, f)
	}
	t.Run("inheriting", func(t *testing.T) { answers(t, allowed) })
	token = remove(t, link)
	t.Run("restricted, the readers above and what they inherited beneath are refused", func(t *testing.T) { answers(t, refused) })
	token = write(t, link)
	t.Run("unrestricted, the same link written back allows them again", func(t *testing.T) { answers(t, allowed) })
}

type places struct {
	old, new                                     *v1.ObjectReference
	oldReader, newReader, oldManager, newManager party
	relationships                                []*v1.Relationship
}

func twoPlaces() places {
	p := places{
		old:        directory(newID()),
		new:        directory(newID()),
		oldReader:  someone("the old place's viewer"),
		newReader:  someone("the new place's viewer"),
		oldManager: someone("the old place's owner"),
		newManager: someone("the new place's owner"),
	}
	p.relationships = []*v1.Relationship{
		relate(p.old, "viewer", p.oldReader.ref),
		relate(p.new, "viewer", p.newReader.ref),
		relate(p.old, "owner", p.oldManager.ref),
		relate(p.new, "owner", p.newManager.ref),
	}
	return p
}

func when(condition bool) outcome {
	if condition {
		return allowed
	}
	return refused
}

func TestMoveInOneWrite(t *testing.T) {
	t.Parallel()
	for _, move := range []struct {
		name     string
		item     func(string) *v1.ObjectReference
		links    func(item, above *v1.ObjectReference) []*v1.Relationship
		inherits bool
	}{
		{"an inheriting directory", directory, inheriting, true},
		{"a restricted directory stays closed to its new readers", directory, placed, false},
		{"a file", file, placed, true},
	} {
		t.Run(move.name, func(t *testing.T) {
			t.Parallel()
			p, item, grantee := twoPlaces(), move.item(newID()), someone("the item's viewer")
			token := write(t, slices.Concat(p.relationships, move.links(item, p.old),
				[]*v1.Relationship{relate(item, "viewer", grantee.ref)})...)
			t.Run("before", func(t *testing.T) {
				expect(t, token, p.oldReader, "view", when(move.inherits), item)
				expect(t, token, p.newReader, "view", refused, item)
				expect(t, token, p.oldManager, "manage", allowed, item)
				expect(t, token, p.newManager, "manage", refused, item)
				expect(t, token, grantee, "view", allowed, item)
			})
			token = update(t, move.links(item, p.new), move.links(item, p.old))
			t.Run("after", func(t *testing.T) {
				expect(t, token, p.oldReader, "view", refused, item)
				expect(t, token, p.newReader, "view", when(move.inherits), item)
				expect(t, token, p.oldManager, "manage", refused, item)
				expect(t, token, p.newManager, "manage", allowed, item)
				expect(t, token, grantee, "view", allowed, item)
			})
		})
	}
}

func TestMoveLeavingTheOldAccessParentLeaks(t *testing.T) {
	t.Parallel()
	p, d := twoPlaces(), directory(newID())
	token := write(t, slices.Concat(p.relationships, inheriting(d, p.old))...)
	t.Run("before", func(t *testing.T) {
		expect(t, token, p.oldReader, "view", allowed, d)
		expect(t, token, p.newReader, "view", refused, d)
		expect(t, token, p.oldManager, "manage", allowed, d)
	})
	token = update(t, inheriting(d, p.new), placed(d, p.old))
	t.Run("the old place's readers still read it", func(t *testing.T) {
		expect(t, token, p.oldReader, "view", allowed, d)
		expect(t, token, p.newReader, "view", allowed, d)
		expect(t, token, p.oldManager, "manage", refused, d)
	})
	token = remove(t, relate(d, "access_parent", itself(p.old)))
	t.Run("removing what was left behind closes it", func(t *testing.T) {
		expect(t, token, p.oldReader, "view", refused, d)
		expect(t, token, p.newReader, "view", allowed, d)
	})
}

func TestChangesStoppedPartwayLeaveLessAccess(t *testing.T) {
	t.Parallel()
	t.Run("restrict", func(t *testing.T) {
		t.Parallel()
		reader, grantee := someone("the root's viewer"), someone("the directory's viewer")
		root, d := directory(newID()), directory(newID())
		token := write(t, slices.Concat(inheriting(d, root), []*v1.Relationship{
			relate(root, "viewer", reader.ref),
			relate(d, "viewer", grantee.ref),
		})...)
		t.Run("start", func(t *testing.T) {
			expect(t, token, reader, "view", allowed, d)
			expect(t, token, grantee, "view", allowed, d)
		})
		token = remove(t, relate(d, "access_parent", itself(root)))
		t.Run("partway, the link removed in SpiceDB alone, which is SpiceDB's end state", func(t *testing.T) {
			expect(t, token, reader, "view", refused, d)
			expect(t, token, grantee, "view", allowed, d)
		})
	})
	t.Run("unrestrict", func(t *testing.T) {
		t.Parallel()
		reader, grantee := someone("the root's viewer"), someone("the directory's viewer")
		root, d := directory(newID()), directory(newID())
		token := write(t, slices.Concat(placed(d, root), []*v1.Relationship{
			relate(root, "viewer", reader.ref),
			relate(d, "viewer", grantee.ref),
		})...)
		t.Run("start, and partway with PostgreSQL's half alone", func(t *testing.T) {
			expect(t, token, reader, "view", refused, d)
			expect(t, token, grantee, "view", allowed, d)
		})
		token = write(t, relate(d, "access_parent", itself(root)))
		t.Run("end", func(t *testing.T) {
			expect(t, token, reader, "view", allowed, d)
			expect(t, token, grantee, "view", allowed, d)
		})
	})
	t.Run("move", func(t *testing.T) {
		t.Parallel()
		p, d, grantee := twoPlaces(), directory(newID()), someone("the directory's viewer")
		token := write(t, slices.Concat(p.relationships, inheriting(d, p.old),
			[]*v1.Relationship{relate(d, "viewer", grantee.ref)})...)
		t.Run("start", func(t *testing.T) {
			expect(t, token, p.oldReader, "view", allowed, d)
			expect(t, token, p.oldManager, "manage", allowed, d)
			expect(t, token, p.newReader, "view", refused, d)
			expect(t, token, p.newManager, "manage", refused, d)
			expect(t, token, grantee, "view", allowed, d)
		})
		token = remove(t, inheriting(d, p.old)...)
		t.Run("partway, the old links removed alone", func(t *testing.T) {
			expect(t, token, p.oldReader, "view", refused, d)
			expect(t, token, p.oldManager, "manage", refused, d)
			expect(t, token, p.newReader, "view", refused, d)
			expect(t, token, p.newManager, "manage", refused, d)
			expect(t, token, grantee, "view", allowed, d)
		})
		token = write(t, inheriting(d, p.new)...)
		t.Run("end", func(t *testing.T) {
			expect(t, token, p.oldReader, "view", refused, d)
			expect(t, token, p.oldManager, "manage", refused, d)
			expect(t, token, p.newReader, "view", allowed, d)
			expect(t, token, p.newManager, "manage", allowed, d)
			expect(t, token, grantee, "view", allowed, d)
		})
	})
}

func TestGrantAndRevokeAtTheNextCheck(t *testing.T) {
	t.Parallel()
	for _, grant := range []struct {
		name    string
		item    func(string) *v1.ObjectReference
		toGroup bool
	}{
		{"a directory to a user", directory, false},
		{"a directory to a group's members", directory, true},
		{"a file to a user", file, false},
	} {
		t.Run(grant.name, func(t *testing.T) {
			t.Parallel()
			item, member := grant.item(newID()), someone("the grantee")
			setup := []*v1.Relationship{relate(item, "owner", user(newID()))}
			grantee := member.ref
			if grant.toGroup {
				g := newID()
				setup = append(setup, relate(group(g), "member", member.ref))
				grantee = members(g)
			}
			viewer := relate(item, "viewer", grantee)
			token := write(t, setup...)
			t.Run("before the grant", func(t *testing.T) { expect(t, token, member, "view", refused, item) })
			token = write(t, viewer)
			t.Run("granted", func(t *testing.T) { expect(t, token, member, "view", allowed, item) })
			token = remove(t, viewer)
			t.Run("revoked", func(t *testing.T) { expect(t, token, member, "view", refused, item) })
		})
	}
}

func TestDeletionLeavesNoAccess(t *testing.T) {
	t.Parallel()
	t.Run("a file", func(t *testing.T) {
		t.Parallel()
		reader, owner, viewer := someone("the directory's viewer"), someone("the file's owner"), someone("the file's viewer")
		d, f := directory(newID()), file(newID())
		relationships := slices.Concat(placed(f, d), []*v1.Relationship{
			relate(f, "owner", owner.ref),
			relate(f, "viewer", viewer.ref),
		})
		token := write(t, append(relationships, relate(d, "viewer", reader.ref))...)
		t.Run("before", func(t *testing.T) {
			expect(t, token, reader, "view", allowed, f)
			expect(t, token, owner, "manage", allowed, f)
			expect(t, token, viewer, "view", allowed, f)
		})
		token = remove(t, relationships...)
		t.Run("deleted, every operation refused", func(t *testing.T) {
			for operation := range fileOperations {
				for _, who := range []party{reader, owner, viewer} {
					expect(t, token, who, operation, refused, f)
				}
			}
		})
	})
	t.Run("a directory", func(t *testing.T) {
		t.Parallel()
		rootReader, rootOwner := someone("the root's viewer"), someone("the root's owner")
		owner, editor := someone("the directory's owner"), someone("the directory's editor")
		root, d, sub, f, deep := directory(newID()), directory(newID()), directory(newID()), file(newID()), file(newID())
		relationships := slices.Concat(inheriting(d, root), inheriting(sub, d), placed(f, d), []*v1.Relationship{
			relate(d, "owner", owner.ref),
			relate(d, "editor", editor.ref),
		})
		token := write(t, slices.Concat(relationships, placed(deep, sub), []*v1.Relationship{
			relate(root, "viewer", rootReader.ref),
			relate(root, "owner", rootOwner.ref),
		})...)
		t.Run("before", func(t *testing.T) {
			expect(t, token, rootReader, "view", allowed, d, f, deep)
			expect(t, token, rootOwner, "manage", allowed, d, f, deep)
			expect(t, token, owner, "manage", allowed, d, f, deep)
			expect(t, token, editor, "edit", allowed, d, f, deep)
		})
		token = remove(t, relationships...)
		everyone := []party{rootReader, rootOwner, owner, editor}
		t.Run("deleted, every operation refused", func(t *testing.T) {
			for operation := range directoryOperations {
				for _, who := range everyone {
					expect(t, token, who, operation, refused, d)
				}
			}
		})
		t.Run("deleted, what files beneath inherited through it is gone", func(t *testing.T) {
			for _, base := range []string{"view", "edit", "manage"} {
				for _, who := range everyone {
					expect(t, token, who, base, refused, f, deep)
				}
			}
		})
	})
	t.Run("a user", func(t *testing.T) {
		t.Parallel()
		deleted, colleague := someone("the deleted user"), someone("a fellow member")
		d, f, shared, g := directory(newID()), file(newID()), directory(newID()), newID()
		relationships := []*v1.Relationship{
			relate(d, "viewer", deleted.ref),
			relate(f, "editor", deleted.ref),
			relate(group(g), "member", deleted.ref),
		}
		token := write(t, append(relationships,
			relate(group(g), "member", colleague.ref),
			relate(shared, "viewer", members(g)))...)
		t.Run("before", func(t *testing.T) {
			expect(t, token, deleted, "view", allowed, d, f, shared)
			expect(t, token, deleted, "edit", allowed, f)
			expect(t, token, colleague, "view", allowed, shared)
		})
		token = remove(t, relationships...)
		t.Run("deleted, refused everywhere it was allowed", func(t *testing.T) {
			expect(t, token, deleted, "view", refused, d, f, shared)
			expect(t, token, deleted, "edit", refused, f)
			expect(t, token, colleague, "view", allowed, shared)
		})
	})
	t.Run("a group, members first, then grants", func(t *testing.T) {
		t.Parallel()
		direct, nested, outsider := someone("a member"), someone("a nested group's member"), someone("an outsider")
		g, inner, d, f := newID(), newID(), directory(newID()), file(newID())
		memberships := []*v1.Relationship{
			relate(group(g), "member", direct.ref),
			relate(group(g), "member", members(inner)),
		}
		grants := []*v1.Relationship{
			relate(d, "viewer", members(g)),
			relate(f, "editor", members(g)),
		}
		token := write(t, slices.Concat(memberships, grants,
			[]*v1.Relationship{relate(group(inner), "member", nested.ref)})...)
		t.Run("before", func(t *testing.T) {
			expect(t, token, direct, "view", allowed, d, f)
			expect(t, token, nested, "edit", allowed, f)
		})
		token = remove(t, memberships...)
		t.Run("partway, the members removed alone, nobody gains", func(t *testing.T) {
			for _, who := range []party{direct, nested, outsider} {
				expect(t, token, who, "view", refused, d, f)
				expect(t, token, who, "edit", refused, f)
			}
		})
		token = remove(t, grants...)
		t.Run("deleted, the grants removed", func(t *testing.T) {
			for _, who := range []party{direct, nested, outsider} {
				expect(t, token, who, "view", refused, d, f)
			}
		})
		newcomer := someone("a user later made a member under the deleted group's ID")
		token = write(t, relate(group(g), "member", newcomer.ref))
		t.Run("deleted, its ID carries no grant", func(t *testing.T) {
			expect(t, token, newcomer, "view", refused, d, f)
		})
	})
}
