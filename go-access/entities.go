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

// Limits states the bounds a provider sets on its reads.
type Limits struct {
	// MaxSearch is the largest Search.Limit the provider accepts.
	MaxSearch int
}
