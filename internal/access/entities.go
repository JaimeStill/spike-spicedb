package access

import (
	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
)

// Imported is the outcome of Service.Import: a token at least as fresh as
// every relationship it wrote, and whether they were touched, because the
// store already held one of them, rather than imported.
type Imported struct {
	Token   *v1.ZedToken
	Touched bool
}

// Relate returns the relationship that gives subject relation on resource.
func Relate(resource *v1.ObjectReference, relation string, subject *v1.SubjectReference) *v1.Relationship {
	return &v1.Relationship{Resource: resource, Relation: relation, Subject: subject}
}

// Object returns the object of type kind with id.
func Object(kind, id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: kind, ObjectId: id}
}

// Itself returns the subject that is the object o itself.
func Itself(o *v1.ObjectReference) *v1.SubjectReference {
	return &v1.SubjectReference{Object: o}
}

// User returns the subject that is the user with id.
func User(id string) *v1.SubjectReference {
	return Itself(Object("user", id))
}

// Members returns the subject that is every member of the group with id.
func Members(group string) *v1.SubjectReference {
	return &v1.SubjectReference{Object: Object("group", group), OptionalRelation: "member"}
}

// LookupPage asks Service.Lookup for one batch of a lookup: at most Limit
// resources, or LookupBatch when Limit is 0, after the cursor After, or from
// the first when After is nil.
type LookupPage struct {
	Limit int
	After *v1.Cursor
}

// Found is one batch of a lookup: the ids of the resources found, and the
// cursor that continues past them, nil once no more remain.
type Found struct {
	IDs  []string
	Next *v1.Cursor
}
