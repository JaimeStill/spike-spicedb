package postgres_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

type engine struct {
	before func(context.Context) error

	mu      sync.Mutex
	links   map[access.Relationship]bool
	writes  []access.Write
	cleared []access.Resource
}

func newEngine(links ...access.Relationship) *engine {
	e := &engine{links: map[access.Relationship]bool{}}
	for _, r := range links {
		e.links[r] = true
	}
	return e
}

func (e *engine) Write(ctx context.Context, write access.Write) (string, error) {
	if e.before != nil {
		if err := e.before(ctx); err != nil {
			return "", err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.writes = append(e.writes, write)
	for _, u := range write.Updates {
		switch u.Operation {
		case access.Touch:
			e.links[u.Relationship] = true
		case access.Delete:
			delete(e.links, u.Relationship)
		default:
			return "", fmt.Errorf("engine: operation %d", u.Operation)
		}
	}
	return token(len(e.writes)), nil
}

func (e *engine) Clear(ctx context.Context, object access.Resource) (string, error) {
	if e.before != nil {
		if err := e.before(ctx); err != nil {
			return "", err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cleared = append(e.cleared, object)
	maps.DeleteFunc(e.links, func(r access.Relationship, _ bool) bool {
		return r.Resource == object || r.Subject.Type == object.Type && r.Subject.ID == object.ID
	})
	return clearing(len(e.cleared)), nil
}

func (e *engine) clearings() []access.Resource {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.cleared)
}

func (e *engine) Limits() access.Limits {
	return access.Limits{MaxUpdates: 10, MaxPreconditions: 10}
}

func (e *engine) written() []access.Write {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.writes)
}

func (e *engine) holds(links ...access.Relationship) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Equal(e.links, newEngine(links...).links)
}

func token(write int) string {
	return fmt.Sprint("written-", write)
}

func clearing(n int) string {
	return fmt.Sprint("cleared-", n)
}

func document(id string) access.Resource {
	return access.Resource{Type: "document", ID: id}
}

func in(item access.Resource, folder string) access.Relationship {
	return access.Relationship{
		Resource: item,
		Relation: "folder",
		Subject:  access.Subject{Type: "folder", ID: folder},
	}
}

func touch(r access.Relationship) access.Update {
	return access.Update{Operation: access.Touch, Relationship: r}
}

func remove(r access.Relationship) access.Update {
	return access.Update{Operation: access.Delete, Relationship: r}
}

func expectWrites(t *testing.T, e *engine, want int) {
	t.Helper()
	if got := e.written(); len(got) != want {
		t.Errorf("the engine took %d writes, want %d: %+v", len(got), want, got)
	}
}

func expectClearings(t *testing.T, e *engine, want ...access.Resource) {
	t.Helper()
	if got := e.clearings(); !slices.Equal(got, want) {
		t.Errorf("the engine cleared %+v, want %+v", got, want)
	}
}
