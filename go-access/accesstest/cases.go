package accesstest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"uuid"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

const (
	tokenRounds = 5
	searchLimit = 2
	searchPages = 100
	readLimit   = 2
)

func preconditionDecides(t *testing.T, s fronts) {
	viewer, viewed := user(), document()
	for _, attempt := range []string{"a new relationship", "one that exists"} {
		if _, err := s.relationships.Write(t.Context(), touch(views(viewed, viewer))); err != nil {
			t.Fatalf("touch %s: %v", attempt, err)
		}
		s.expect(t, access.Consistent(), question(viewer, viewed), true)
	}

	held := access.Precondition{Requirement: access.MustExist, Relationship: views(viewed, viewer)}
	for _, c := range []struct {
		name        string
		requirement access.Requirement
		exists      bool
		holds       bool
	}{
		{"MustExist held", access.MustExist, true, true},
		{"MustExist unheld", access.MustExist, false, false},
		{"MustNotExist held", access.MustNotExist, false, true},
		{"MustNotExist unheld", access.MustNotExist, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			guard, named, other, leaving, joining := document(), user(), user(), user(), user()
			updates := []access.Relationship{views(guard, other), views(guard, leaving)}
			if c.exists {
				updates = append(updates, views(guard, named))
			}
			s.write(t, touch(updates...))

			_, err := s.relationships.Write(t.Context(), access.Write{
				Updates: []access.Update{
					{Operation: access.Touch, Relationship: views(guard, joining)},
					{Operation: access.Delete, Relationship: views(guard, leaving)},
				},
				Preconditions: []access.Precondition{held, {Requirement: c.requirement, Relationship: views(guard, named)}},
			})
			if c.holds && err != nil {
				t.Errorf("write: got %v, want no error", err)
			}
			if !c.holds && !errors.Is(err, access.ErrPreconditionFailed) {
				t.Errorf("write: got %v, want ErrPreconditionFailed", err)
			}
			s.expect(t, access.Consistent(), question(joining, guard), c.holds)
			s.expect(t, access.Consistent(), question(leaving, guard), !c.holds)
		})
	}

	t.Run("no other failure is a failed precondition", func(t *testing.T) {
		misnamed := views(viewed, viewer)
		misnamed.Relation = "unknown"
		_, err := s.relationships.Write(t.Context(), access.Write{
			Updates:       []access.Update{{Operation: access.Touch, Relationship: misnamed}},
			Preconditions: []access.Precondition{held},
		})
		expectFailure(t, "write of an unknown relation", err)
		unknown := question(viewer, viewed)
		unknown.Action.Name = "unknown"
		_, err = s.authority.Evaluate(t.Context(), access.Consistent(), unknown)
		expectFailure(t, "evaluate an unknown permission", err)
	})
}

func tokenReflects(t *testing.T, s fronts) {
	viewer, direct, shared, team := user(), document(), document(), group()
	s.write(t, touch(views(shared, members(team))))
	joined := access.Relationship{Resource: team, Relation: "member", Subject: viewer}
	for range tokenRounds {
		for _, c := range []struct {
			name  string
			write access.Write
			want  bool
		}{
			{"touch", touch(views(direct, viewer), joined), true},
			{"touch again", touch(views(direct, viewer), joined), true},
			{"delete", remove(views(direct, viewer), joined), false},
			{"delete again", remove(views(direct, viewer), joined), false},
		} {
			at := access.AtLeast(s.write(t, c.write))
			s.expect(t, at, question(viewer, direct), c.want)
			s.expect(t, at, question(viewer, shared), c.want)
			decisions, err := s.authority.Evaluations(t.Context(), at, []access.Evaluation{question(viewer, direct), question(viewer, shared)})
			if want := []bool{c.want, c.want}; err != nil || !slices.Equal(decisions, want) {
				t.Errorf("evaluations at the token of %s: got %v, %v, want %v", c.name, decisions, err, want)
			}
			var want []string
			if c.want {
				want = []string{direct.ID, shared.ID}
				slices.Sort(want)
			}
			if got := s.search(t, at, viewer); !slices.Equal(got, want) {
				t.Errorf("search at the token of %s: got %v, want %v", c.name, got, want)
			}
		}
	}
}

func (s Suite) bulkInOrder(t *testing.T, provider fronts) {
	viewer := user()
	documents := make([]access.Resource, s.Bulk/2+1)
	viewed := make([]bool, len(documents))
	last := (s.Bulk - 1) % len(documents)
	var grants []access.Relationship
	for i := range documents {
		documents[i] = document()
		viewed[i] = i%3 == 0 || i%7 == 0 || i == last
		if viewed[i] {
			grants = append(grants, views(documents[i], viewer))
		}
	}
	var token string
	for batch := range slices.Chunk(grants, provider.relationships.Limits().MaxUpdates) {
		token = provider.write(t, touch(batch...))
	}

	evaluations := make([]access.Evaluation, s.Bulk)
	want := make([]bool, s.Bulk)
	for i := range evaluations {
		evaluations[i] = question(viewer, documents[i%len(documents)])
		want[i] = viewed[i%len(documents)]
	}
	got, err := provider.authority.Evaluations(t.Context(), access.AtLeast(token), evaluations)
	if err != nil {
		t.Fatalf("%d evaluations: %v", s.Bulk, err)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("decision %d of %d: got %v, want %v", i, s.Bulk, got[i], want[i])
		}
	}
}

func lookupKeepsLimit(t *testing.T, s fronts) {
	viewer, team := user(), group()
	grants := []access.Relationship{
		{Resource: team, Relation: "member", Subject: viewer},
		views(document(), user()),
	}
	var want []string
	for i := range 4 * searchLimit {
		d := document()
		want = append(want, d.ID)
		if i%3 != 1 {
			grants = append(grants, views(d, viewer))
		}
		if i%3 != 0 {
			grants = append(grants, views(d, members(team)))
		}
	}
	slices.Sort(want)
	at := access.AtLeast(s.write(t, touch(grants...)))
	if got := s.search(t, at, viewer); !slices.Equal(got, want) {
		t.Errorf("search along its cursor: got %v, want %v", got, want)
	}
}

func authored(document access.Resource, author access.Subject) access.Relationship {
	return access.Relationship{Resource: document, Relation: "author", Subject: author}
}

func relationshipsPage(t *testing.T, s fronts) {
	read, other, team := document(), document(), group()
	author := authored(read, user())
	viewers := []access.Relationship{views(read, members(team)), views(read, user()), views(read, user()), views(read, user())}
	s.write(t, touch(append(slices.Clone(viewers), author, views(other, user()), authored(other, user()),
		access.Relationship{Resource: team, Relation: "member", Subject: user()})...))
	for _, c := range []struct {
		name     string
		relation string
		want     []access.Relationship
	}{
		{"every relation", "", append(slices.Clone(viewers), author)},
		{"viewer alone", "viewer", viewers},
		{"author alone", "author", []access.Relationship{author}},
	} {
		got := s.inspect(t, access.Consistent(), access.Inspection{Resource: read, Relation: c.relation}, 1)
		expectRelationships(t, c.name, got, c.want)
	}
	expectRelationships(t, "a resource with none", s.inspect(t, access.Consistent(), access.Inspection{Resource: document()}, 1), nil)
}

func relationshipsKeepLimit(t *testing.T, s fronts) {
	read := document()
	var want []access.Relationship
	for range 4 * readLimit {
		want = append(want, views(read, user()))
	}
	s.write(t, touch(want...))
	for _, limits := range [][]int{{readLimit}, {1, 2 * readLimit, readLimit}, {s.inspector.Limits().MaxRelationships}} {
		got := s.inspect(t, access.Consistent(), access.Inspection{Resource: read}, limits...)
		expectRelationships(t, fmt.Sprintf("at the limits %v", limits), got, want)
	}
}

func relationshipsReflect(t *testing.T, s fronts) {
	read, viewer := document(), user()
	kept := views(read, user())
	s.write(t, touch(kept))
	for range tokenRounds {
		for _, c := range []struct {
			name  string
			write access.Write
			want  []access.Relationship
		}{
			{"touch", touch(views(read, viewer)), []access.Relationship{kept, views(read, viewer)}},
			{"delete", remove(views(read, viewer)), []access.Relationship{kept}},
		} {
			at := access.AtLeast(s.write(t, c.write))
			for name, freshness := range map[string]access.Freshness{"fully consistent": access.Consistent(), "at the token": at} {
				got := s.inspect(t, freshness, access.Inspection{Resource: read}, readLimit)
				expectRelationships(t, name+" after a "+c.name, got, c.want)
			}
		}
	}
}

type bystanders struct {
	person, another access.Subject
	team, otherTeam access.Resource
	page, otherPage access.Resource
}

func clearsAnObject(t *testing.T, s fronts) {
	unrelated := func(string) string { return uuid.New().String() }
	extended := func(id string) string { return id + "0" }
	for _, c := range []struct {
		name   string
		object func(bystanders) access.Resource
		naming func(bystanders) []access.Relationship
		others func(bystanders) []access.Relationship
	}{
		{
			name:   "a resource, and a subject through a relation",
			object: func(b bystanders) access.Resource { return b.team },
			naming: func(b bystanders) []access.Relationship {
				return []access.Relationship{joins(b.team, b.person), joins(b.team, b.another), views(b.page, members(b.team)), views(b.otherPage, members(b.team))}
			},
			others: func(b bystanders) []access.Relationship {
				return []access.Relationship{joins(b.otherTeam, b.person), views(b.page, members(b.otherTeam)), views(b.page, b.person)}
			},
		},
		{
			name:   "a subject of two resource types",
			object: func(b bystanders) access.Resource { return access.Resource{Type: b.person.Type, ID: b.person.ID} },
			naming: func(b bystanders) []access.Relationship {
				return []access.Relationship{joins(b.team, b.person), views(b.page, b.person), authored(b.page, b.person), views(b.otherPage, b.person)}
			},
			others: func(b bystanders) []access.Relationship {
				return []access.Relationship{joins(b.team, b.another), views(b.page, b.another), authored(b.page, b.another), views(b.page, members(b.team))}
			},
		},
		{
			name:   "a resource through two relations",
			object: func(b bystanders) access.Resource { return b.page },
			naming: func(b bystanders) []access.Relationship {
				return []access.Relationship{views(b.page, b.person), views(b.page, members(b.team)), authored(b.page, b.person)}
			},
			others: func(b bystanders) []access.Relationship {
				return []access.Relationship{views(b.otherPage, b.person), views(b.otherPage, members(b.team)), joins(b.team, b.person)}
			},
		},
	} {
		for beside, otherID := range map[string]func(string) string{"an unrelated id": unrelated, "an id it is a prefix of": extended} {
			t.Run(c.name+", beside "+beside, func(t *testing.T) {
				person, team, page := user(), group(), document()
				b := bystanders{
					person: person, another: access.Subject{Type: person.Type, ID: otherID(person.ID)},
					team: team, otherTeam: access.Resource{Type: team.Type, ID: otherID(team.ID)},
					page: page, otherPage: access.Resource{Type: page.Type, ID: otherID(page.ID)},
				}
				s.clears(t, c.object(b), c.naming(b), c.others(b))
			})
		}
	}

	t.Run("beside another type's equal id", func(t *testing.T) {
		person, page := user(), document()
		team := access.Resource{Type: "group", ID: page.ID}
		namesake := access.Subject{Type: person.Type, ID: page.ID}
		s.clears(t, team,
			[]access.Relationship{joins(team, person), views(document(), members(team))},
			[]access.Relationship{views(page, person), views(document(), namesake)})
	})

	t.Run("of more relationships than one write carries", func(t *testing.T) {
		page, person := document(), user()
		var asResource, asSubject []access.Relationship
		for range s.relationships.Limits().MaxUpdates + 1 {
			asResource = append(asResource, views(page, user()))
			asSubject = append(asSubject, views(document(), person))
		}
		s.clears(t, page, asResource, nil)
		s.writeAll(t, asSubject)
		at := access.AtLeast(s.clear(t, access.Resource{Type: person.Type, ID: person.ID}))
		if got := s.search(t, at, person); len(got) != 0 {
			t.Errorf("a subject of %d relationships, cleared: still views %d documents", len(asSubject), len(got))
		}
	})
}

func (s fronts) clears(t *testing.T, object access.Resource, naming, others []access.Relationship) {
	t.Helper()
	s.clear(t, object)
	for range tokenRounds {
		s.writeAll(t, slices.Concat(naming, others))
		for _, round := range []string{"cleared", "cleared again"} {
			at := access.AtLeast(s.clear(t, object))
			for name, freshness := range map[string]access.Freshness{"at the token": at, "fully consistent": access.Consistent()} {
				expectRelationships(t, round+", "+name, s.held(t, freshness, slices.Concat(naming, others)), others)
			}
		}
	}
}

func (s fronts) held(t *testing.T, freshness access.Freshness, written []access.Relationship) []access.Relationship {
	t.Helper()
	read := map[access.Resource]bool{}
	var held []access.Relationship
	for _, r := range written {
		if !read[r.Resource] {
			read[r.Resource] = true
			held = append(held, s.inspect(t, freshness, access.Inspection{Resource: r.Resource}, s.inspector.Limits().MaxRelationships)...)
		}
	}
	return held
}

func (s fronts) writeAll(t *testing.T, relationships []access.Relationship) {
	t.Helper()
	for batch := range slices.Chunk(relationships, s.relationships.Limits().MaxUpdates) {
		s.write(t, touch(batch...))
	}
}

func (s fronts) clear(t *testing.T, object access.Resource) string {
	t.Helper()
	token, err := s.relationships.Clear(t.Context(), object)
	if err != nil {
		t.Fatalf("clear %+v: %v", object, err)
	}
	if token == "" {
		t.Fatalf("clear %+v: got no token", object)
	}
	return token
}

func unknownPermissionFails(t *testing.T, s fronts) {
	viewer, viewed := user(), document()
	at := access.AtLeast(s.write(t, touch(views(viewed, viewer))))
	s.expect(t, at, question(viewer, viewed), true)

	unknown := question(viewer, viewed)
	unknown.Action.Name = "unknown"
	s.expectEveryReadFails(t, at, unknown)
}

func mistypedIDRefused(t *testing.T, s fronts) {
	viewer, viewed := user(), document()
	at := access.AtLeast(s.write(t, touch(views(viewed, viewer))))
	s.expect(t, at, question(viewer, viewed), true)

	mistypedUser, mistypedDocument := viewer, viewed
	mistypedUser.ID += "0"
	mistypedDocument.ID += "0"
	mistyped := []access.Evaluation{question(mistypedUser, viewed), question(viewer, mistypedDocument)}
	for _, e := range mistyped {
		s.expect(t, at, e, false)
	}
	decisions, err := s.authority.Evaluations(t.Context(), at, append(mistyped, question(viewer, viewed)))
	if want := []bool{false, false, true}; err != nil || !slices.Equal(decisions, want) {
		t.Errorf("evaluations of mistyped ids: got %v, %v, want %v", decisions, err, want)
	}
	if got := s.search(t, at, mistypedUser); len(got) != 0 {
		t.Errorf("search of a mistyped user: got %v, want no ids", got)
	}
}

func (s Suite) wrongKeyFails(t *testing.T, right fronts) {
	viewer, viewed := user(), document()
	at := access.AtLeast(right.write(t, touch(views(viewed, viewer))))
	right.expect(t, at, question(viewer, viewed), true)

	wrong := front(s.NewWrongKey(t))
	wrong.expectEveryReadFails(t, at, question(viewer, viewed))
	_, err := wrong.inspector.Relationships(t.Context(), at, access.Inspection{Resource: viewed, Limit: 1})
	expectFailure(t, "read of relationships", err)
	_, err = wrong.relationships.Write(t.Context(), remove(views(viewed, viewer)))
	expectFailure(t, "write", err)
	_, err = wrong.relationships.Clear(t.Context(), viewed)
	expectFailure(t, "clear", err)
	right.expect(t, access.Consistent(), question(viewer, viewed), true)
}

func (s Suite) tellsUnansweredFromRefused(t *testing.T, right fronts) {
	group, member := group(), user()
	write := touch(joins(group, member))
	late, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	_, err := right.relationships.Write(late, write)
	expectUnavailable(t, "a write out of time", err, true)
	_, err = right.relationships.Clear(late, group)
	expectUnavailable(t, "a clearing out of time", err, true)

	unknown := joins(group, member)
	unknown.Relation = "unknown"
	_, err = right.relationships.Write(t.Context(), touch(unknown))
	expectUnavailable(t, "a write of an unknown relation", err, false)
	wrong := front(s.NewWrongKey(t))
	_, err = wrong.relationships.Write(t.Context(), write)
	expectUnavailable(t, "a write with a wrong key", err, false)
	_, err = wrong.relationships.Clear(t.Context(), group)
	expectUnavailable(t, "a clearing with a wrong key", err, false)
}

func (s fronts) write(t *testing.T, write access.Write) string {
	t.Helper()
	token, err := s.relationships.Write(t.Context(), write)
	if err != nil {
		t.Fatalf("write %d updates: %v", len(write.Updates), err)
	}
	if token == "" {
		t.Fatalf("write %d updates: got no token", len(write.Updates))
	}
	return token
}

func (s fronts) expect(t *testing.T, freshness access.Freshness, evaluation access.Evaluation, want bool) {
	t.Helper()
	got, err := s.authority.Evaluate(t.Context(), freshness, evaluation)
	if err != nil || got != want {
		t.Errorf("evaluate %+v: got %v, %v, want %v", evaluation, got, err, want)
	}
}

func (s fronts) search(t *testing.T, freshness access.Freshness, viewer access.Subject) []string {
	t.Helper()
	query := lookup(question(viewer, document()), min(searchLimit, s.authority.Limits().MaxSearch))
	var ids []string
	for range searchPages {
		page, err := s.authority.Search(t.Context(), freshness, query)
		if err != nil {
			t.Fatalf("search after %d ids: %v", len(ids), err)
		}
		if len(page.IDs) > query.Limit {
			t.Errorf("search page: got %d ids, want at most %d", len(page.IDs), query.Limit)
		}
		ids = append(ids, page.IDs...)
		if page.Token == "" {
			slices.Sort(ids)
			return slices.Compact(ids)
		}
		query.Token = page.Token
	}
	t.Fatalf("search: no last page in %d pages", searchPages)
	return nil
}

func (s fronts) inspect(t *testing.T, freshness access.Freshness, inspection access.Inspection, limits ...int) []access.Relationship {
	t.Helper()
	var found []access.Relationship
	for i := range searchPages {
		inspection.Limit = min(limits[i%len(limits)], s.inspector.Limits().MaxRelationships)
		page, err := s.inspector.Relationships(t.Context(), freshness, inspection)
		if err != nil {
			t.Fatalf("read of relationships after %d: %v", len(found), err)
		}
		if len(page.Relationships) > inspection.Limit {
			t.Errorf("page of relationships: got %d, want at most %d", len(page.Relationships), inspection.Limit)
		}
		found = append(found, page.Relationships...)
		if page.Token == "" {
			return found
		}
		inspection.Token = page.Token
	}
	t.Fatalf("read of relationships: no last page in %d pages", searchPages)
	return nil
}

func expectRelationships(t *testing.T, what string, got, want []access.Relationship) {
	t.Helper()
	times := map[access.Relationship]int{}
	for _, r := range got {
		times[r]++
	}
	for _, r := range want {
		times[r]--
	}
	for r, n := range times {
		if n != 0 {
			t.Errorf("relationships, %s: got %+v %d times more than wanted", what, r, n)
		}
	}
}

func (s fronts) expectEveryReadFails(t *testing.T, freshness access.Freshness, evaluation access.Evaluation) {
	t.Helper()
	_, err := s.authority.Evaluate(t.Context(), freshness, evaluation)
	expectFailure(t, "evaluate", err)
	_, err = s.authority.Evaluations(t.Context(), freshness, []access.Evaluation{evaluation})
	expectFailure(t, "evaluations", err)
	_, err = s.authority.Search(t.Context(), freshness, lookup(evaluation, 1))
	expectFailure(t, "search", err)
}

func expectFailure(t *testing.T, operation string, err error) {
	t.Helper()
	if err == nil || errors.Is(err, access.ErrPreconditionFailed) {
		t.Errorf("%s: got %v, want an error other than ErrPreconditionFailed", operation, err)
	}
}

func expectUnavailable(t *testing.T, operation string, err error, want bool) {
	t.Helper()
	if err == nil || errors.Is(err, access.ErrUnavailable) != want {
		t.Errorf("%s: got %v, want an error that matches ErrUnavailable: %v", operation, err, want)
	}
}

func user() access.Subject {
	return access.Subject{Type: "user", ID: uuid.New().String()}
}

func group() access.Resource {
	return access.Resource{Type: "group", ID: uuid.New().String()}
}

func document() access.Resource {
	return access.Resource{Type: "document", ID: uuid.New().String()}
}

func members(group access.Resource) access.Subject {
	return access.Subject{Type: group.Type, ID: group.ID, Relation: "member"}
}

func joins(group access.Resource, member access.Subject) access.Relationship {
	return access.Relationship{Resource: group, Relation: "member", Subject: member}
}

func views(document access.Resource, viewer access.Subject) access.Relationship {
	return access.Relationship{Resource: document, Relation: "viewer", Subject: viewer}
}

func question(viewer access.Subject, document access.Resource) access.Evaluation {
	return access.Evaluation{Subject: viewer, Action: access.Action{Name: "view"}, Resource: document}
}

func lookup(e access.Evaluation, limit int) access.Search {
	return access.Search{Subject: e.Subject, Action: e.Action, ResourceType: e.Resource.Type, Limit: limit}
}

func touch(relationships ...access.Relationship) access.Write {
	return write(access.Touch, relationships)
}

func remove(relationships ...access.Relationship) access.Write {
	return write(access.Delete, relationships)
}

func write(operation access.Operation, relationships []access.Relationship) access.Write {
	updates := make([]access.Update, len(relationships))
	for i, r := range relationships {
		updates[i] = access.Update{Operation: operation, Relationship: r}
	}
	return access.Write{Updates: updates}
}
