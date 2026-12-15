package spicedb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// EvaluationBatch is the most evaluations one request carries, SpiceDB's
// fixed cap on one CheckBulkPermissions. [Client.Evaluations] splits a longer
// list.
const EvaluationBatch = 10_000

// Evaluate decides one evaluation with CheckPermission. A permission that
// depends on a caveat's missing context is refused.
func (c *Client) Evaluate(ctx context.Context, freshness access.Freshness, evaluation access.Evaluation) (bool, error) {
	consistency, err := consistencyOf(freshness)
	if err != nil {
		return false, err
	}
	response, err := c.api.CheckPermission(ctx, &v1.CheckPermissionRequest{
		Consistency: consistency,
		Resource:    object(evaluation.Resource.Type, evaluation.Resource.ID),
		Permission:  evaluation.Action.Name,
		Subject:     subject(evaluation.Subject),
	})
	if err != nil {
		return false, fmt.Errorf("spicedb: check permission: %w", err)
	}
	return allowed(response.GetPermissionship()), nil
}

// Evaluations decides every evaluation with CheckBulkPermissions, in their
// order, at most [EvaluationBatch] to a request. The first request reads at
// the freshness and every later one at the exact snapshot the first was
// checked at, so the decisions reflect one revision. One evaluation's error
// fails them all.
func (c *Client) Evaluations(ctx context.Context, freshness access.Freshness, evaluations []access.Evaluation) ([]bool, error) {
	consistency, err := consistencyOf(freshness)
	if err != nil {
		return nil, err
	}
	decisions := make([]bool, 0, len(evaluations))
	for batch := range slices.Chunk(evaluations, EvaluationBatch) {
		response, err := c.api.CheckBulkPermissions(ctx, &v1.CheckBulkPermissionsRequest{
			Consistency: consistency,
			Items:       items(batch),
		})
		if err != nil {
			return nil, fmt.Errorf("spicedb: check bulk permissions: %w", err)
		}
		if len(response.GetPairs()) != len(batch) {
			return nil, fmt.Errorf("spicedb: check bulk permissions: %d answers to %d checks", len(response.GetPairs()), len(batch))
		}
		for _, pair := range response.GetPairs() {
			if failure := pair.GetError(); failure != nil {
				return nil, fmt.Errorf("spicedb: check bulk permissions: evaluation %d: %w", len(decisions), status.ErrorProto(failure))
			}
			decisions = append(decisions, allowed(pair.GetItem().GetPermissionship()))
		}
		if len(decisions) == len(batch) {
			consistency = &v1.Consistency{Requirement: &v1.Consistency_AtExactSnapshot{AtExactSnapshot: response.GetCheckedAt()}}
		}
	}
	return decisions, nil
}

func items(evaluations []access.Evaluation) []*v1.CheckBulkPermissionsRequestItem {
	items := make([]*v1.CheckBulkPermissionsRequestItem, len(evaluations))
	for i, e := range evaluations {
		items[i] = &v1.CheckBulkPermissionsRequestItem{
			Resource:   object(e.Resource.Type, e.Resource.ID),
			Permission: e.Action.Name,
			Subject:    subject(e.Subject),
		}
	}
	return items
}

func allowed(permissionship v1.CheckPermissionResponse_Permissionship) bool {
	return permissionship == v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION
}

// Search returns one page of the search from LookupResources, continuing
// from SpiceDB's cursor, which it returns as the Page's Token. A continued
// search reads at its first page's revision. SpiceDB can return an id more
// than once, on one page or across them. A page that fills the limit has a
// Token, even when no more ids follow.
func (c *Client) Search(ctx context.Context, freshness access.Freshness, search access.Search) (access.Page, error) {
	consistency, err := consistencyOf(freshness)
	if err != nil {
		return access.Page{}, err
	}
	request := &v1.LookupResourcesRequest{
		Consistency:        consistency,
		ResourceObjectType: search.ResourceType,
		Permission:         search.Action.Name,
		Subject:            subject(search.Subject),
		OptionalLimit:      uint32(search.Limit),
	}
	if search.Token != "" {
		request.OptionalCursor = &v1.Cursor{Token: search.Token}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.api.LookupResources(ctx, request)
	if err != nil {
		return access.Page{}, fmt.Errorf("spicedb: lookup resources: %w", err)
	}
	var page access.Page
	var last string
	returned := 0
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return access.Page{}, fmt.Errorf("spicedb: lookup resources: %w", err)
		}
		returned++
		last = response.GetAfterResultCursor().GetToken()
		if response.GetPermissionship() == v1.LookupPermissionship_LOOKUP_PERMISSIONSHIP_HAS_PERMISSION {
			page.IDs = append(page.IDs, response.GetResourceObjectId())
		}
	}
	if returned < search.Limit {
		return page, nil
	}
	if last == "" {
		return access.Page{}, fmt.Errorf("spicedb: lookup resources: no cursor after a full page of %d", returned)
	}
	page.Token = last
	return page, nil
}

func consistencyOf(freshness access.Freshness) (*v1.Consistency, error) {
	switch freshness.Consistency {
	case access.Fastest:
		return &v1.Consistency{Requirement: &v1.Consistency_MinimizeLatency{MinimizeLatency: true}}, nil
	case access.AtLeastAsFresh:
		return &v1.Consistency{Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: &v1.ZedToken{Token: freshness.Token}}}, nil
	case access.FullyConsistent:
		return &v1.Consistency{Requirement: &v1.Consistency_FullyConsistent{FullyConsistent: true}}, nil
	default:
		return nil, fmt.Errorf("spicedb: unknown consistency %d", freshness.Consistency)
	}
}
