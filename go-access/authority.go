package access

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strconv"
)

// Authority is the front callers read through. It refuses a malformed read
// before any call to its [Reader], and issues its own search tokens, each
// binding the provider's token to the search that produced it. An Authority
// is safe for concurrent use when its Reader is.
type Authority struct {
	reader Reader
	limits Limits
}

// New fronts reader, reading its Limits once. It panics on a nil reader.
func New(reader Reader) *Authority {
	if reader == nil {
		panic("access: New requires a Reader")
	}
	return &Authority{reader: reader, limits: reader.Limits()}
}

// Limits returns the provider's bounds as New read them.
func (a *Authority) Limits() Limits {
	return a.limits
}

// Evaluate decides whether the evaluation's subject may take its action on
// its resource.
func (a *Authority) Evaluate(ctx context.Context, freshness Freshness, evaluation Evaluation) (bool, error) {
	decision, err := a.reader.Evaluate(ctx, freshness, evaluation)
	if err != nil {
		return false, fmt.Errorf("access: evaluate: %w", err)
	}
	return decision, nil
}

// Evaluations decides every evaluation, one decision each, in their order.
// No evaluations is refused with [ErrNoEvaluations]; a provider that returns
// a different count of decisions is an error.
func (a *Authority) Evaluations(ctx context.Context, freshness Freshness, evaluations []Evaluation) ([]bool, error) {
	if len(evaluations) == 0 {
		return nil, ErrNoEvaluations
	}
	decisions, err := a.reader.Evaluations(ctx, freshness, evaluations)
	if err != nil {
		return nil, fmt.Errorf("access: evaluations: %w", err)
	}
	if len(decisions) != len(evaluations) {
		return nil, fmt.Errorf("access: evaluations: %d decisions to %d evaluations", len(decisions), len(evaluations))
	}
	return decisions, nil
}

// Search returns one page of the ids of the resources of search.ResourceType
// on which search.Subject may take search.Action. A Limit outside 1 to
// Limits.MaxSearch is refused with [ErrLimit]. An empty Token asks for the
// first page; a Page's Token continues the search, and is refused with
// [ErrTokenMismatch] under a different subject, action, resource type,
// limit, or freshness than the first page used, or with [ErrInvalidToken]
// when no Authority issued it. A Page's empty Token ends the search.
func (a *Authority) Search(ctx context.Context, freshness Freshness, search Search) (Page, error) {
	if err := checkLimit(search.Limit, a.limits.MaxSearch); err != nil {
		return Page{}, err
	}
	mark := fingerprint(freshness, "search", search.Subject.Type, search.Subject.ID, search.Subject.Relation,
		search.Action.Name, search.ResourceType, strconv.Itoa(search.Limit))
	if search.Token != "" {
		provider, err := unwrap(search.Token, mark)
		if err != nil {
			return Page{}, err
		}
		search.Token = provider
	}
	page, err := a.reader.Search(ctx, freshness, search)
	if err != nil {
		return Page{}, fmt.Errorf("access: search: %w", err)
	}
	if page.Token != "" {
		page.Token = wrap(page.Token, mark)
	}
	return page, nil
}

func checkLimit(limit, most int) error {
	if limit < 1 || limit > most {
		return fmt.Errorf("%w: %d is outside 1 to %d", ErrLimit, limit, most)
	}
	return nil
}

func fingerprint(freshness Freshness, read string, fields ...string) [sha256.Size]byte {
	var b []byte
	field := func(s string) {
		b = binary.AppendUvarint(b, uint64(len(s)))
		b = append(b, s...)
	}
	field(read)
	for _, f := range fields {
		field(f)
	}
	b = binary.AppendVarint(b, int64(freshness.Consistency))
	if freshness.Consistency == AtLeastAsFresh {
		field(freshness.Token)
	}
	return sha256.Sum256(b)
}

func wrap(provider string, mark [sha256.Size]byte) string {
	return base64.RawURLEncoding.EncodeToString(append(mark[:], provider...))
}

func unwrap(token string, mark [sha256.Size]byte) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) <= sha256.Size {
		return "", ErrInvalidToken
	}
	if !bytes.Equal(raw[:sha256.Size], mark[:]) {
		return "", ErrTokenMismatch
	}
	return string(raw[sha256.Size:]), nil
}
