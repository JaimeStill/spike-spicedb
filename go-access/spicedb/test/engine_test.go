//go:build integration

package spicedb_test

import (
	"slices"
	"testing"
	"uuid"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
)

func grants(count int) (access.Subject, []access.Relationship) {
	who := access.Subject{Type: "user", ID: uuid.New().String()}
	relationships := make([]access.Relationship, count)
	for i := range relationships {
		relationships[i] = access.Relationship{
			Resource: access.Resource{Type: "document", ID: uuid.New().String()},
			Relation: "viewer",
			Subject:  who,
		}
	}
	return who, relationships
}

func expectExactly(t *testing.T, client *spicedb.Client, freshness access.Freshness, who access.Subject, relationships []access.Relationship) {
	t.Helper()
	var want []string
	for _, r := range relationships {
		want = append(want, r.Resource.ID)
	}
	slices.Sort(want)
	got, err := access.New(client).Gather(t.Context(), freshness, access.Search{
		Subject:      who,
		Action:       access.Action{Name: "view"},
		ResourceType: "document",
		Limit:        client.Limits().MaxSearch,
	}, len(want)+1)
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %d documents, want exactly the %d granted", len(got), len(want))
	}
}

func TestImport_RepeatsAndConverges(t *testing.T) {
	client := engine(t)
	who, relationships := grants(2_500)
	half := relationships[:1_250]
	for _, step := range []struct {
		name          string
		relationships []access.Relationship
		touched       bool
	}{
		{"import", half, false},
		{"repeat", half, true},
		{"import of some held and some new", relationships, true},
		{"repeat of them all", relationships, true},
	} {
		got, err := client.Import(t.Context(), step.relationships)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got.Token == "" || got.Touched != step.touched {
			t.Errorf("%s: got %+v, want a token and Touched %v", step.name, got, step.touched)
		}
		expectExactly(t, client, access.AtLeast(got.Token), who, step.relationships)
	}
}

func TestImport_LeavesNothingOfARefusedImport(t *testing.T) {
	client := engine(t)
	who, relationships := grants(2_500)
	refused := slices.Clone(relationships)
	refused[len(refused)-1].Relation = "unknown"
	if got, err := client.Import(t.Context(), refused); err == nil {
		t.Errorf("got %+v, want an error", got)
	}
	expectExactly(t, client, access.Consistent(), who, nil)
}

func TestWriteSchema_AgainLeavesRelationshipsAndAnswers(t *testing.T) {
	client := engine(t)
	who, relationships := grants(100)
	if _, err := client.Import(t.Context(), relationships); err != nil {
		t.Fatalf("Import: %v", err)
	}
	expectExactly(t, client, access.Consistent(), who, relationships)

	if err := client.WriteSchema(t.Context(), model); err != nil {
		t.Fatalf("WriteSchema: %v", err)
	}
	expectExactly(t, client, access.Consistent(), who, relationships)

	stranger, unrelated := grants(1)
	held := make([]access.Precondition, len(relationships))
	for i, r := range relationships {
		held[i] = access.Precondition{Requirement: access.MustExist, Relationship: r}
	}
	if _, err := access.NewRelationships(client).Write(t.Context(), access.Write{
		Updates:       []access.Update{{Operation: access.Touch, Relationship: unrelated[0]}},
		Preconditions: held,
	}); err != nil {
		t.Errorf("a write requiring every relationship: %v", err)
	}
	refused, err := access.New(client).Evaluate(t.Context(), access.Consistent(), access.Evaluation{
		Subject:  stranger,
		Action:   access.Action{Name: "view"},
		Resource: relationships[0].Resource,
	})
	if err != nil || refused {
		t.Errorf("a stranger's evaluation: got %v, %v, want a refusal", refused, err)
	}
}
