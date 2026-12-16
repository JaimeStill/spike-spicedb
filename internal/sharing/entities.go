package sharing

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"

	access "github.com/JaimeStill/spike-spicedb/go-access"
)

// Role is what a grant gives its holder, or, in an [Entry] on a group,
// [RoleMember].
type Role string

const (
	// RoleViewer may open.
	RoleViewer Role = "viewer"

	// RoleEditor may open and edit.
	RoleEditor Role = "editor"

	// RoleOwner may open, edit, and manage.
	RoleOwner Role = "owner"

	// RoleMember is being in a group. It is not a grant's role, so it isn't
	// [Role.Valid].
	RoleMember Role = "member"
)

var roles = []Role{RoleViewer, RoleEditor, RoleOwner}

func rolesOn(itemType string) []Role {
	if itemType == groupType {
		return []Role{RoleMember}
	}
	return roles
}

// Valid reports whether r is one of the roles a grant can give.
func (r Role) Valid() bool {
	return slices.Contains(roles, r)
}

// NoRole is the [Entry.Role] of a revoke, and of a member's removal.
const NoRole Role = ""

const maxHolderID = 1024

var holderID = regexp.MustCompile(`^[a-zA-Z0-9/_|\-=+]+$`)

// ValidHolderID reports whether SpiceDB takes id as the id of one user or
// group: 1 to 1,024 ASCII letters, digits, and the characters / _ | - = +. It
// refuses *, which SpiceDB takes to mean every user. An [Entry] under any other
// id could never be applied. See docs/libraries.md
func ValidHolderID(id string) bool {
	return len(id) <= maxHolderID && holderID.MatchString(id)
}

// User returns the holder that is the user with id.
func User(id string) access.Subject {
	return access.Subject{Type: userType, ID: id}
}

// Group returns the holder that is the members of the group with id.
func Group(id string) access.Subject {
	return access.Subject{Type: groupType, ID: id, Relation: string(RoleMember)}
}

// GroupResource returns the group with id as what a membership is on.
func GroupResource(id string) access.Resource {
	return access.Resource{Type: groupType, ID: id}
}

// Entry is one change to a grant or to a membership, as the access log records
// it.
type Entry struct {
	// On is the item the grant is on, or the [GroupResource] the member is in.
	On access.Resource

	// Holder is a [User] or a [Group], whose id is a [ValidHolderID].
	Holder access.Subject

	// Role is the one role the holder has on the item from now on, in place of
	// any other, or [NoRole] when its access there is revoked. On a group it is
	// [RoleMember], or NoRole when the member is removed.
	Role Role

	// By is the user who made the change.
	By string
}

// Grant is one grant that gives access to an item, as it was given.
type Grant struct {
	// Holder is the user who holds it, or the group whose members do, with the
	// Relation that names them.
	Holder access.Subject

	Role Role

	// On is what the grant was made on: the item, or a directory above it.
	On access.Resource

	// ManageOnly is whether the grant lets its holder manage the item and not
	// open it: an owner's, made above a restricted directory.
	ManageOnly bool
}

// Page asks for one page of an access list.
type Page struct {
	// Size is the most grants the page holds, at least 1.
	Size int

	// After is the position the page continues from; empty asks for the first
	// page.
	After Cursor
}

// AccessList is one page of an access list.
type AccessList struct {
	Grants []Grant

	// Next continues past the page; empty means no grant follows.
	Next Cursor
}

// MemberPage asks for one page of a group's members.
type MemberPage struct {
	// Size is the most members the page holds, at least 1.
	Size int

	// After is the position the page continues from; empty asks for the first
	// page.
	After MemberCursor
}

// MemberList is one page of a group's members.
type MemberList struct {
	// Members are users, and groups whose members are members too, each as the
	// [Entry.Holder] of a membership is.
	Members []access.Subject

	// Next continues past the page; empty means no member follows.
	Next MemberCursor
}

// MemberCursor is an opaque position in one group's members, issued as
// MemberList.Next and accepted back only for the same group.
type MemberCursor string

// Cursor is an opaque position in one item's access list, issued as
// AccessList.Next and accepted back only for the same item while the
// directories above it and their restrictions stay as they were.
type Cursor string

type cursorBody struct {
	Item  string `json:"i"`
	Chain string `json:"c"`
	position
}

type position struct {
	Place int    `json:"p"`
	Token string `json:"t,omitempty"`
}

func (p position) after(token string) position {
	if token == "" {
		return position{Place: p.Place + 1}
	}
	return position{Place: p.Place, Token: token}
}

type place struct {
	access.Resource
	manageOnly bool
}

func (p place) inspection(limit int, token string) access.Inspection {
	inspection := access.Inspection{Resource: p.Resource, Limit: limit, Token: token}
	if p.manageOnly {
		inspection.Relation = string(RoleOwner)
	}
	return inspection
}

func (p place) grants(relationships []access.Relationship) []Grant {
	var grants []Grant
	for _, r := range relationships {
		if role := Role(r.Relation); role.Valid() {
			grants = append(grants, Grant{Holder: r.Subject, Role: role, On: p.Resource, ManageOnly: p.manageOnly})
		}
	}
	return grants
}

type chain []place

func chainOf(item access.Resource, directories []directory) chain {
	var c chain
	if item.Type != directoryType {
		c = append(c, place{Resource: item})
	}
	manageOnly := false
	for _, d := range directories {
		c = append(c, place{Type: directoryType, ID: d.id, manageOnly: manageOnly})
		manageOnly = manageOnly || d.restricted
	}
	return c
}

func (c chain) digest() string {
	h := sha256.New()
	for _, p := range c {
		h.Write([]byte(p.Type + ":" + p.ID + ":" + strconv.FormatBool(p.manageOnly) + "\n"))
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (c chain) encode(at position) Cursor {
	body, err := json.Marshal(cursorBody{Item: c.item(), Chain: c.digest(), position: at})
	if err != nil {
		panic(err)
	}
	return Cursor(base64.RawURLEncoding.EncodeToString(body))
}

func (c chain) decode(after Cursor) (position, error) {
	if after == "" {
		return position{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(string(after))
	if err != nil {
		return position{}, ErrCursor
	}
	var body cursorBody
	if err := json.Unmarshal(raw, &body); err != nil || body.Item != c.item() {
		return position{}, ErrCursor
	}
	if body.Chain != c.digest() {
		return position{}, ErrTreeChanged
	}
	if body.Place < 0 || body.Place >= len(c) {
		return position{}, ErrCursor
	}
	return body.position, nil
}

func (c chain) item() string {
	return c[0].Type + ":" + c[0].ID
}
