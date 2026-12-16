package spicedb_test

import (
	"slices"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
)

func TestNew_RefusesAMissingInput(t *testing.T) {
	cases := map[string]struct{ endpoint, key string }{
		"endpoint": {"", key},
		"key":      {"127.0.0.1:50051", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := spicedb.New(c.endpoint, c.key); err == nil {
				t.Errorf("New(%q, %q): got no error", c.endpoint, c.key)
			}
		})
	}
}

func TestNew_CallsNothing(t *testing.T) {
	s := &standIn{}
	client := serve(t, s)
	access.New(client)
	access.NewInspector(client)
	access.NewRelationships(client)
	if len(s.keys) != 0 {
		t.Errorf("SpiceDB called %d times, want 0", len(s.keys))
	}
}

func TestNew_SucceedsWhileSpiceDBIsDown(t *testing.T) {
	listener := listen(t)
	if err := listener.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	client := connect(t, listener.Addr().String(), key)
	_, err := access.New(client).Evaluate(t.Context(), access.Freshness{}, evaluation("allowed"))
	if status.Code(err) != codes.Unavailable {
		t.Errorf("Evaluate: got %v, want Unavailable", err)
	}
}

func TestClient_SendsThePresharedKey(t *testing.T) {
	s := &standIn{}
	if err := serve(t, s).WriteSchema(t.Context(), "definition user {}"); err != nil {
		t.Fatalf("WriteSchema: %v", err)
	}
	if want := []string{"Bearer " + key}; !slices.Equal(s.keys, want) {
		t.Errorf("authorization: got %v, want %v", s.keys, want)
	}
}

func TestWriteSchema_WritesTheTextEachTime(t *testing.T) {
	const text = "definition user {}"
	s := &standIn{}
	client := serve(t, s)
	for range 2 {
		if err := client.WriteSchema(t.Context(), text); err != nil {
			t.Fatalf("WriteSchema: %v", err)
		}
	}
	if want := []string{text, text}; !slices.Equal(s.schemas, want) {
		t.Errorf("schemas written: got %q, want %q", s.schemas, want)
	}
	if len(s.keys) != 2 {
		t.Errorf("SpiceDB called %d times, want 2", len(s.keys))
	}
}

func TestWriteSchema_WrapsARefusal(t *testing.T) {
	client := serve(t, &standIn{err: status.Error(codes.InvalidArgument, "parse error")})
	if err := client.WriteSchema(t.Context(), "nonsense"); status.Code(err) != codes.InvalidArgument {
		t.Errorf("got %v, want InvalidArgument", err)
	}
}
