//go:build integration

package spicedb_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"uuid"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	authzed "github.com/authzed/authzed-go/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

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

func TestReadRelationships_ContinuesAtTheFirstPagesRevision(t *testing.T) {
	client := engine(t)
	read := access.Resource{Type: "document", ID: uuid.New().String()}
	touches, deletes := access.Write{}, access.Write{}
	held := map[access.Relationship]bool{}
	for range 3 {
		r := access.Relationship{Resource: read, Relation: "viewer", Subject: access.Subject{Type: "user", ID: uuid.New().String()}}
		held[r] = true
		touches.Updates = append(touches.Updates, access.Update{Operation: access.Touch, Relationship: r})
		deletes.Updates = append(deletes.Updates, access.Update{Operation: access.Delete, Relationship: r})
	}
	relationships, inspector := access.NewRelationships(client), access.NewInspector(client)
	if _, err := relationships.Write(t.Context(), touches); err != nil {
		t.Fatal(err)
	}
	inspect := func(limit int, token string) access.RelationshipPage {
		page, err := inspector.Relationships(t.Context(), access.Consistent(), access.Inspection{Resource: read, Limit: limit, Token: token})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := inspect(1, "")
	if _, err := relationships.Write(t.Context(), deletes); err != nil {
		t.Fatal(err)
	}
	second := inspect(5, first.Token)
	for _, r := range append(first.Relationships, second.Relationships...) {
		if !held[r] {
			t.Errorf("got %+v, want one of those left", r)
		}
		delete(held, r)
	}
	if len(held) != 0 || second.Token != "" {
		t.Errorf("the pages lack %v and end with token %q, want every relationship of the first page's revision", held, second.Token)
	}
	if again := inspect(5, ""); len(again.Relationships) != 0 {
		t.Errorf("a read begun after the delete: got %v, want none", again.Relationships)
	}
}

func TestReadRelationships_RefusesACursorSpiceDBCannotRead(t *testing.T) {
	client := engine(t)
	for _, token := range []string{"not base64!", "Zm9yZ2Vk", "CgIIAQ=="} {
		_, err := client.ReadRelationships(t.Context(), access.Consistent(), access.Inspection{
			Resource: access.Resource{Type: "document", ID: uuid.New().String()}, Limit: 1, Token: token,
		})
		if !errors.Is(err, access.ErrInvalidToken) {
			t.Errorf("the cursor %q: got %v, want ErrInvalidToken", token, err)
		}
	}
}

type bearer string

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(b)}, nil
}

func (bearer) RequireTransportSecurity() bool { return false }

func direct(t *testing.T) *authzed.Client {
	t.Helper()
	api, err := authzed.NewClient(environment(t, "SPICEDB_ENDPOINT"),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(bearer(environment(t, "SPICEDB_KEY"))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = api.Close() })
	return api
}

func TestSpiceDBRefusesACursorUnderAnotherLimit(t *testing.T) {
	client := engine(t)
	who, relationships := grants(1)
	read := relationships[0].Resource
	var write access.Write
	for _, subject := range []access.Subject{who, {Type: "user", ID: uuid.New().String()}} {
		write.Updates = append(write.Updates, access.Update{
			Operation:    access.Touch,
			Relationship: access.Relationship{Resource: read, Relation: "viewer", Subject: subject},
		})
	}
	if _, err := access.NewRelationships(client).Write(t.Context(), write); err != nil {
		t.Fatal(err)
	}
	api := direct(t)
	first := func(limit uint32, cursor *v1.Cursor) (*v1.ReadRelationshipsResponse, error) {
		stream, err := api.ReadRelationships(t.Context(), &v1.ReadRelationshipsRequest{
			Consistency:        fullyConsistent,
			RelationshipFilter: &v1.RelationshipFilter{ResourceType: read.Type, OptionalResourceId: read.ID},
			OptionalLimit:      limit,
			OptionalCursor:     cursor,
		})
		if err != nil {
			return nil, err
		}
		return stream.Recv()
	}
	found, err := first(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first(1, found.AfterResultCursor); err != nil {
		t.Errorf("the same limit: %v", err)
	}
	if _, err := first(2, found.AfterResultCursor); status.Code(err) != codes.InvalidArgument {
		t.Errorf("another limit: got %v, want InvalidArgument", err)
	}
	if _, err := first(1_001, nil); err == nil {
		t.Error("a limit past 1,000: got no error")
	}
}
