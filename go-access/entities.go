package access

// Subject is who asks: an object of a type, or, with a Relation, the set of
// subjects that relation names on that object, such as a group's members.
type Subject struct {
	// Type is the subject's object type, such as "user" or "group".
	Type string

	// ID is the subject's object id.
	ID string

	// Relation, when not empty, names the relation on the object whose
	// subjects are meant.
	Relation string
}

// Action is what the subject would do: the name of a permission.
type Action struct {
	// Name is the permission's name, such as "view".
	Name string
}

// Resource is what the action targets: an object of a type.
type Resource struct {
	// Type is the resource's object type, such as "document".
	Type string

	// ID is the resource's object id.
	ID string
}

// Evaluation asks whether a subject may take an action on a resource.
type Evaluation struct {
	Subject  Subject
	Action   Action
	Resource Resource
}

// Consistency is how fresh a read must be.
type Consistency int

const (
	// Fastest takes the provider's fastest answer, which may lag the latest
	// write. It is the zero value.
	Fastest Consistency = iota

	// AtLeastAsFresh answers at least as fresh as a provider's token.
	AtLeastAsFresh

	// FullyConsistent answers as of the latest write.
	FullyConsistent
)

// Freshness is the freshness choice every read carries. Its zero value is
// [Fastest].
type Freshness struct {
	// Consistency is the choice.
	Consistency Consistency

	// Token is the provider's opaque token an [AtLeastAsFresh] read answers
	// at least as fresh as; the other choices ignore it.
	Token string
}

// AtLeast returns the freshness at least as fresh as the provider's token.
func AtLeast(token string) Freshness {
	return Freshness{Consistency: AtLeastAsFresh, Token: token}
}

// Consistent returns the fully consistent freshness.
func Consistent() Freshness {
	return Freshness{Consistency: FullyConsistent}
}

// Search asks for the ids of the resources of one type on which a subject
// may take an action, one page at a time.
type Search struct {
	Subject      Subject
	Action       Action
	ResourceType string

	// Limit is the most ids one page returns.
	Limit int

	// Token continues the search from the page that returned it; empty asks
	// for the first page.
	Token string
}

// Page is one page of a search's ids and the token for the next.
type Page struct {
	// IDs are the ids of the resources the page found.
	IDs []string

	// Token continues the search; empty means the search has no more pages.
	Token string
}

// Inspection asks for the relationships written on one resource, one page at
// a time.
type Inspection struct {
	Resource Resource

	// Relation, when not empty, narrows the read to the relationships through
	// the relation it names.
	Relation string

	// Limit is the most relationships one page returns. It can differ from one
	// page to the next.
	Limit int

	// Token continues the read from the page that returned it; empty asks for
	// the first page.
	Token string
}

// RelationshipPage is one page of an inspection's relationships and the token
// for the next.
type RelationshipPage struct {
	// Relationships are the relationships the page found.
	Relationships []Relationship

	// Token continues the read; empty means it has no more pages.
	Token string
}

// Limits states the bounds a provider sets on its reads and writes.
type Limits struct {
	// MaxSearch is the largest Search.Limit the provider accepts.
	MaxSearch int

	// MaxRelationships is the largest Inspection.Limit the provider accepts.
	MaxRelationships int

	// MaxUpdates is the most updates one write carries.
	MaxUpdates int

	// MaxPreconditions is the most preconditions one write carries.
	MaxPreconditions int
}

// Relationship relates a subject to a resource through a relation, such as
// a user who is a document's viewer.
type Relationship struct {
	Resource Resource

	// Relation is the relation's name on the resource, such as "viewer".
	Relation string

	Subject Subject
}

// Operation is what an update does to its relationship.
type Operation int

const (
	// Touch writes the relationship, whether or not it exists.
	Touch Operation = iota + 1

	// Delete removes the relationship, whether or not it exists.
	Delete
)

// Update is one change a write makes to one relationship.
type Update struct {
	Operation    Operation
	Relationship Relationship
}

// Requirement is what a precondition requires of its relationship.
type Requirement int

const (
	// MustExist requires the relationship to exist.
	MustExist Requirement = iota + 1

	// MustNotExist requires the relationship not to exist.
	MustNotExist
)

// Precondition is a requirement a write's relationships must meet for the
// write to apply.
type Precondition struct {
	Requirement  Requirement
	Relationship Relationship
}

// Write is one atomic write: every update applies, or none does, and only
// when every precondition holds.
type Write struct {
	// Updates are the changes, applied in their order.
	Updates []Update

	// Preconditions are the requirements the write applies under; none
	// applies it unconditionally.
	Preconditions []Precondition
}
