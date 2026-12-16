package items

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-web-sdk"
	"github.com/standards-lab/sqlate"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

// NotAppliedType is the type of the 503 problem that answers a change that is
// recorded and not yet applied. Its id member is the changed item's id, or the
// id of the group that was deleted or whose member changed. A 503 of any other
// type means that nothing was recorded.
const NotAppliedType = "https://github.com/JaimeStill/spike-spicedb/blob/main/docs/service.md#recorded-not-yet-applied"

const (
	termParam       = "q"
	maxCommandBytes = 16 << 10
)

var pageLimits = web.Limits{DefaultSize: lists.DefaultPageSize, MaxSize: lists.MaxPageSize, Cursor: true}

// Sweeper finishes deletes, as package sweeper's does in a running program.
type Sweeper interface {
	// Nudge wakes the Sweeper for a delete that just committed, and never blocks.
	Nudge()
}

// Sweepers finish what the routes' deletes leave. Both are required.
type Sweepers struct {
	// Items finishes a directory's delete.
	Items Sweeper

	// Groups finishes a group's.
	Groups Sweeper
}

type handler struct {
	service  *Service
	sweepers Sweepers
	logger   *slog.Logger
}

// Routes returns the routes over service, one group for each resource, which
// the caller mounts beneath the middleware that names each request's caller:
//
//   - GET /directories/{id} opens a directory, and GET /files/{id} a file.
//     The ETag is the record's version, as If-Match takes it.
//   - GET /directories/{id}/entries is one page of a directory.
//   - GET /directories/{id}/access and GET /files/{id}/access are one page of
//     the grants that give access to the item.
//   - POST /directories/{id}/directories creates a directory in the directory,
//     and POST /directories/{id}/files a file. Each takes a JSON object, a
//     [CreateDirectory] or a [CreateFile], and answers 201 with the new item's
//     record, its ETag, and its Location.
//   - POST /directories/{id}/rename and POST /files/{id}/rename rename an item,
//     and POST /directories/{id}/move and POST /files/{id}/move move it. Each
//     takes the item's version in If-Match and a JSON object, a [Rename] or a
//     [Move], and answers 204 with the new version as the ETag.
//   - DELETE /files/{id} deletes a file, and DELETE /directories/{id} a
//     directory and everything in it. Each takes the item's version in If-Match
//     and no body, and answers 204. A file's does even when its cleanup failed
//     and the sweeper will finish it, which logger then receives. A directory's
//     wakes sweepers.Items, which does all of its cleanup.
//   - POST /directories/{id}/restrict restricts a directory, and POST
//     /directories/{id}/unrestrict lets it inherit again. Each takes no body
//     and answers 204.
//   - POST /directories/{id}/grant and POST /files/{id}/grant give a user or a
//     group one role on the item, and POST /directories/{id}/revoke and POST
//     /files/{id}/revoke take it back. Each takes a JSON object, a [Grant] or a
//     [Revoke], and answers 204.
//   - GET /shared is one page of what is shared with the caller.
//   - GET /search?q= is one page of what the caller's search finds; with no
//     q it finds every item the caller may see.
//   - GET /groups is one page of every group's id and name, for any caller.
//   - POST /groups creates a group and answers 201 with its record, and POST
//     /groups/{id}/rename renames one and answers 204. Each takes a JSON
//     object, a [NameGroup].
//   - DELETE /groups/{id} deletes a group, with its members still in it. It
//     takes no If-Match and no body, and answers 204. Once the group is deleted
//     it wakes sweepers.Groups, whether or not the request cleared what it was
//     granted.
//   - GET /groups/{id}/members is one page of a group's direct members.
//   - POST /groups/{id}/add puts a user or a group in a group, and POST
//     /groups/{id}/remove takes one out. Each takes a JSON object, an
//     [AddMember] or a [RemoveMember], and answers 204.
//
// Each list takes a size and the cursor its last page returned, and refuses
// any other parameter. logger receives the cause of every 5xx. Routes panics
// when service, either of sweepers, or logger is nil.
func Routes(service *Service, sweepers Sweepers, logger *slog.Logger) []*web.Group {
	if service == nil {
		panic("items: Routes requires a Service")
	}
	if sweepers.Items == nil || sweepers.Groups == nil {
		panic("items: Routes requires both Sweepers")
	}
	h := &handler{service: service, sweepers: sweepers, logger: logger}
	ew := web.NewErrorWriter(logger, problem)
	group := func(prefix string) *web.Group {
		g := web.NewGroup(prefix)
		g.SetErrorWriter(ew)
		return g
	}
	directories, files, shared, search := group("/directories"), group("/files"), group("/shared"), group("/search")
	known := group("/groups")
	directories.HandleErr("GET", "/{id}", h.openDirectory)
	directories.HandleErr("DELETE", "/{id}", h.deleteDirectory)
	directories.HandleErr("GET", "/{id}/entries", h.directoryPage)
	directories.HandleErr("GET", "/{id}/access", h.accessList(directoryType))
	directories.HandleErr("POST", "/{id}/directories", h.createDirectory)
	directories.HandleErr("POST", "/{id}/files", h.createFile)
	directories.HandleErr("POST", "/{id}/restrict", onDirectory(service.Restrict))
	directories.HandleErr("POST", "/{id}/unrestrict", onDirectory(service.Unrestrict))
	directories.HandleErr("POST", "/{id}/grant", onItem(directoryType, service.Grant))
	directories.HandleErr("POST", "/{id}/revoke", onItem(directoryType, service.Revoke))
	directories.HandleErr("POST", "/{id}/rename", atVersion(directoryType, service.Rename))
	directories.HandleErr("POST", "/{id}/move", atVersion(directoryType, service.Move))
	files.HandleErr("GET", "/{id}", h.openFile)
	files.HandleErr("DELETE", "/{id}", h.deleteFile)
	files.HandleErr("GET", "/{id}/access", h.accessList(fileType))
	files.HandleErr("POST", "/{id}/grant", onItem(fileType, service.Grant))
	files.HandleErr("POST", "/{id}/revoke", onItem(fileType, service.Revoke))
	files.HandleErr("POST", "/{id}/rename", atVersion(fileType, service.Rename))
	files.HandleErr("POST", "/{id}/move", atVersion(fileType, service.Move))
	shared.HandleErr("GET", "", h.sharedWithMe)
	search.HandleErr("GET", "", h.search)
	known.HandleErr("GET", "", h.groups)
	known.HandleErr("POST", "", h.createGroup)
	known.HandleErr("POST", "/{id}/rename", onID(service.RenameGroup))
	known.HandleErr("DELETE", "/{id}", h.deleteGroup)
	known.HandleErr("GET", "/{id}/members", h.members)
	known.HandleErr("POST", "/{id}/add", onID(service.AddMember))
	known.HandleErr("POST", "/{id}/remove", onID(service.RemoveMember))
	return []*web.Group{directories, files, shared, search, known}
}

func (h *handler) openDirectory(w http.ResponseWriter, r *http.Request) error {
	id, err := web.PathUUID(r, "id")
	if err != nil {
		return err
	}
	d, err := h.service.OpenDirectory(r.Context(), identity.Caller(r.Context()), id)
	if err != nil {
		return err
	}
	return writeRecord(w, http.StatusOK, d.Version, d)
}

func (h *handler) openFile(w http.ResponseWriter, r *http.Request) error {
	id, err := web.PathUUID(r, "id")
	if err != nil {
		return err
	}
	f, err := h.service.OpenFile(r.Context(), identity.Caller(r.Context()), id)
	if err != nil {
		return err
	}
	return writeRecord(w, http.StatusOK, f.Version, f)
}

func (h *handler) createDirectory(w http.ResponseWriter, r *http.Request) error {
	parentID, command, err := parseCreate[CreateDirectory](w, r)
	if err != nil {
		return err
	}
	d, err := h.service.CreateDirectory(r.Context(), identity.Caller(r.Context()), parentID, command)
	if err != nil {
		return err
	}
	w.Header().Set("Location", locate(r, "/directories/", d.ID))
	return writeRecord(w, http.StatusCreated, d.Version, d)
}

func (h *handler) createFile(w http.ResponseWriter, r *http.Request) error {
	parentID, command, err := parseCreate[CreateFile](w, r)
	if err != nil {
		return err
	}
	f, err := h.service.CreateFile(r.Context(), identity.Caller(r.Context()), parentID, command)
	if err != nil {
		return err
	}
	w.Header().Set("Location", locate(r, "/files/", f.ID))
	return writeRecord(w, http.StatusCreated, f.Version, f)
}

func parseCreate[T any](w http.ResponseWriter, r *http.Request) (parentID string, command T, err error) {
	if parentID, err = web.PathUUID(r, "id"); err != nil {
		return "", command, err
	}
	command, err = web.DecodeJSON[T](w, r, maxCommandBytes)
	return parentID, command, err
}

func locate(r *http.Request, collection, id string) string {
	mount, _, _ := strings.Cut(r.URL.Path, "/directories/")
	return mount + collection + id
}

func writeRecord(w http.ResponseWriter, status int, version int64, record any) error {
	tagVersion(w, version)
	return web.WriteJSON(w, status, record)
}

func tagVersion(w http.ResponseWriter, version int64) {
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, version))
}

func (h *handler) directoryPage(w http.ResponseWriter, r *http.Request) error {
	id, err := web.PathUUID(r, "id")
	if err != nil {
		return err
	}
	q, err := parseUnfiltered(r)
	if err != nil {
		return err
	}
	listing, err := h.service.DirectoryPage(r.Context(), identity.Caller(r.Context()), id, pageOf(q))
	if err != nil {
		return err
	}
	return writeListing(w, q, listing)
}

func (h *handler) accessList(itemType string) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.PathUUID(r, "id")
		if err != nil {
			return err
		}
		q, err := parseUnfiltered(r)
		if err != nil {
			return err
		}
		item, page := access.Resource{Type: itemType, ID: id}, sharing.Page{Size: q.Size, After: sharing.Cursor(q.Cursor)}
		list, err := h.service.AccessList(r.Context(), identity.Caller(r.Context()), item, page)
		if err != nil {
			return err
		}
		return writeAccessList(w, q, list)
	}
}

func onDirectory(run func(ctx context.Context, caller, id string) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.PathUUID(r, "id")
		if err != nil {
			return err
		}
		if err := run(r.Context(), identity.Caller(r.Context()), id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func onItem[T any](itemType string, run func(ctx context.Context, caller string, item access.Resource, command T) error) func(http.ResponseWriter, *http.Request) error {
	return onID(func(ctx context.Context, caller, id string, command T) error {
		return run(ctx, caller, access.Resource{Type: itemType, ID: id}, command)
	})
}

func onID[T any](run func(ctx context.Context, caller, id string, command T) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.PathUUID(r, "id")
		if err != nil {
			return err
		}
		command, err := web.DecodeJSON[T](w, r, maxCommandBytes)
		if err != nil {
			return err
		}
		if err := run(r.Context(), identity.Caller(r.Context()), id, command); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func atVersion[T any](itemType string, run func(ctx context.Context, caller string, item access.Resource, version int64, command T) (int64, error)) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.PathUUID(r, "id")
		if err != nil {
			return err
		}
		version, err := web.IfMatch(r)
		if err != nil {
			return err
		}
		command, err := web.DecodeJSON[T](w, r, maxCommandBytes)
		if err != nil {
			return err
		}
		changed, err := run(r.Context(), identity.Caller(r.Context()), access.Resource{Type: itemType, ID: id}, version, command)
		if err != nil {
			return err
		}
		tagVersion(w, changed)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func parseDelete(r *http.Request) (id string, version int64, err error) {
	if id, err = web.PathUUID(r, "id"); err != nil {
		return "", 0, err
	}
	version, err = web.IfMatch(r)
	return id, version, err
}

func (h *handler) deleteDirectory(w http.ResponseWriter, r *http.Request) error {
	id, version, err := parseDelete(r)
	if err != nil {
		return err
	}
	if err := h.service.DeleteDirectory(r.Context(), identity.Caller(r.Context()), id, version); err != nil {
		return err
	}
	h.sweepers.Items.Nudge()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *handler) deleteFile(w http.ResponseWriter, r *http.Request) error {
	id, version, err := parseDelete(r)
	if err != nil {
		return err
	}
	err = h.service.DeleteFile(r.Context(), identity.Caller(r.Context()), id, version)
	if errors.Is(err, changes.ErrNotCleared) {
		h.logger.WarnContext(r.Context(), "a file is deleted, and the sweeper will finish its cleanup", "id", id, "error", err)
		err = nil
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *handler) sharedWithMe(w http.ResponseWriter, r *http.Request) error {
	q, err := parseUnfiltered(r)
	if err != nil {
		return err
	}
	listing, err := h.service.SharedWithMe(r.Context(), identity.Caller(r.Context()), pageOf(q))
	if err != nil {
		return err
	}
	return writeListing(w, q, listing)
}

func (h *handler) search(w http.ResponseWriter, r *http.Request) error {
	q, err := parsePage(r)
	if err != nil {
		return err
	}
	term, err := parseTerm(q.Filters)
	if err != nil {
		return err
	}
	listing, err := h.service.Search(r.Context(), identity.Caller(r.Context()), term, pageOf(q))
	if err != nil {
		return err
	}
	return writeListing(w, q, listing)
}

func (h *handler) groups(w http.ResponseWriter, r *http.Request) error {
	q, err := parseUnfiltered(r)
	if err != nil {
		return err
	}
	listing, err := h.service.Groups(r.Context(), groups.Page{Size: q.Size, After: groups.Cursor(q.Cursor)})
	if err != nil {
		return err
	}
	next := string(listing.Next)
	return web.WriteJSON(w, http.StatusOK, web.NewPage(listing.Groups, q, web.Paging{Total: &listing.Total, More: next != "", Next: next}))
}

func (h *handler) createGroup(w http.ResponseWriter, r *http.Request) error {
	command, err := web.DecodeJSON[NameGroup](w, r, maxCommandBytes)
	if err != nil {
		return err
	}
	created, err := h.service.CreateGroup(r.Context(), identity.Caller(r.Context()), command)
	if err != nil {
		return err
	}
	return web.WriteJSON(w, http.StatusCreated, created)
}

func (h *handler) deleteGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := web.PathUUID(r, "id")
	if err != nil {
		return err
	}
	err = h.service.DeleteGroup(r.Context(), identity.Caller(r.Context()), id)
	if _, deleted := errors.AsType[*NotAppliedError](err); deleted || err == nil {
		h.sweepers.Groups.Nudge()
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *handler) members(w http.ResponseWriter, r *http.Request) error {
	id, err := web.PathUUID(r, "id")
	if err != nil {
		return err
	}
	q, err := parseUnfiltered(r)
	if err != nil {
		return err
	}
	page := sharing.MemberPage{Size: q.Size, After: sharing.MemberCursor(q.Cursor)}
	list, err := h.service.Members(r.Context(), identity.Caller(r.Context()), id, page)
	if err != nil {
		return err
	}
	members := make([]reference, len(list.Members))
	for i, m := range list.Members {
		members[i] = reference{Kind: m.Type, ID: m.ID}
	}
	next := string(list.Next)
	return web.WriteJSON(w, http.StatusOK, web.NewPage(members, q, web.Paging{More: next != "", Next: next}))
}

func parsePage(r *http.Request) (web.Query, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return web.Query{}, web.Problem{Status: http.StatusBadRequest, Detail: "the query string is malformed"}
	}
	q, err := web.ParseQuery(values, pageLimits)
	if err != nil {
		return web.Query{}, err
	}
	if q.Page > 1 {
		return web.Query{}, &web.QueryError{Param: "page", Value: values.Get("page"), Reason: "this list continues by cursor"}
	}
	if len(q.Sort) > 0 {
		return web.Query{}, &web.QueryError{Param: "sort", Value: values.Get("sort"), Reason: "this list has one order"}
	}
	return q, nil
}

func parseUnfiltered(r *http.Request) (web.Query, error) {
	q, err := parsePage(r)
	if err != nil {
		return web.Query{}, err
	}
	return q, refuseFilters(q.Filters)
}

func refuseFilters(filters []web.Filter) error {
	if len(filters) == 0 {
		return nil
	}
	return &web.QueryError{Param: filters[0].Field, Value: strings.Join(filters[0].Values, ", "), Reason: "this list doesn't take it"}
}

func parseTerm(filters []web.Filter) (string, error) {
	term := ""
	for _, f := range filters {
		if f.Field != termParam || f.Op != "" {
			return "", refuseFilters([]web.Filter{f})
		}
		if len(f.Values) > 1 {
			return "", &web.QueryError{Param: termParam, Value: strings.Join(f.Values, ", "), Reason: "must be given once"}
		}
		term = f.Values[0]
	}
	if !utf8.ValidString(term) || strings.ContainsRune(term, 0) {
		return "", &web.QueryError{Param: termParam, Value: term, Reason: "must be UTF-8 text with no NUL"}
	}
	return term, nil
}

func pageOf(q web.Query) lists.Page {
	return lists.Page{Size: q.Size, After: lists.Cursor(q.Cursor)}
}

type entry struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Kind     lists.Kind `json:"kind"`
	NameOnly bool       `json:"name_only"`
}

func writeListing(w http.ResponseWriter, q web.Query, listing lists.Listing) error {
	entries := make([]entry, len(listing.Entries))
	for i, e := range listing.Entries {
		entries[i] = entry(e)
	}
	next := string(listing.Next)
	return web.WriteJSON(w, http.StatusOK, web.NewPage(entries, q, web.Paging{Total: &listing.Total, More: next != "", Next: next}))
}

type reference struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type grant struct {
	Holder     reference    `json:"holder"`
	Role       sharing.Role `json:"role"`
	On         reference    `json:"on"`
	ManageOnly bool         `json:"manage_only"`
}

func writeAccessList(w http.ResponseWriter, q web.Query, list sharing.AccessList) error {
	grants := make([]grant, len(list.Grants))
	for i, g := range list.Grants {
		grants[i] = grant{
			Holder:     reference{Kind: g.Holder.Type, ID: g.Holder.ID},
			Role:       g.Role,
			On:         reference{Kind: g.On.Type, ID: g.On.ID},
			ManageOnly: g.ManageOnly,
		}
	}
	next := string(list.Next)
	return web.WriteJSON(w, http.StatusOK, web.NewPage(grants, q, web.Paging{More: next != "", Next: next}))
}

func problem(err error) (web.Problem, bool) {
	if e, ok := errors.AsType[*NotAppliedError](err); ok {
		return web.Problem{
			Type:   NotAppliedType,
			Title:  "Recorded, Not Yet Applied",
			Status: http.StatusServiceUnavailable,
			Detail: "the change is recorded and will be applied; until then, access may be as it was",
			Extras: map[string]any{"id": e.ID},
		}, true
	}
	if e, ok := errors.AsType[*InvalidError](err); ok {
		return web.Problem{Status: http.StatusBadRequest, Detail: "the " + e.Field + " " + e.Reason}, true
	}
	switch {
	case errors.Is(err, changes.ErrUncertain):
		return web.Problem{Status: http.StatusInternalServerError, Detail: "the change may be recorded; making it again is safe"}, true
	case errors.Is(err, changes.ErrRoot):
		return web.Problem{Status: http.StatusBadRequest, Detail: "the root directory can't be renamed, moved, deleted, restricted, or unrestricted"}, true
	case errors.Is(err, changes.ErrAlreadyThere):
		return web.Problem{Status: http.StatusBadRequest, Detail: "the item is already in that directory"}, true
	case errors.Is(err, tree.ErrVersionMismatch):
		return web.Problem{Status: http.StatusPreconditionFailed, Detail: "the item is not at the version If-Match names"}, true
	case errors.Is(err, tree.ErrStale):
		return web.Problem{Status: http.StatusConflict, Detail: "an item the request names changed while the request was being checked"}, true
	case errors.Is(err, blobfs.ErrCycle):
		return web.Problem{Status: http.StatusConflict, Detail: "a directory can't move into itself or a directory beneath it"}, true
	case errors.Is(err, sharing.ErrLastOwner):
		return web.Problem{Status: http.StatusConflict, Detail: "the root directory must keep an owner who is a user, in a grant of their own"}, true
	case errors.Is(err, changes.ErrTooDeep):
		return web.Problem{Status: http.StatusConflict, Detail: "a directory would be below the level limit"}, true
	case errors.Is(err, blobfs.ErrNameTaken), errors.Is(err, blobfs.ErrDeleting):
		return web.Problem{Status: http.StatusConflict, Detail: "the name is taken in that directory"}, true
	case errors.Is(err, groups.ErrNameTaken):
		return web.Problem{Status: http.StatusConflict, Detail: "another group has the name"}, true
	case errors.Is(err, groups.ErrCycle):
		return web.Problem{Status: http.StatusConflict, Detail: "a group can't be inside itself, directly or through other groups"}, true
	case errors.Is(err, groups.ErrChainTooLong):
		return web.Problem{Status: http.StatusConflict, Detail: fmt.Sprintf("a chain of nested groups would hold more than %d groups", groups.MaxChain)}, true
	case errors.Is(err, groups.ErrNotFound):
		return web.Problem{Status: http.StatusNotFound, Detail: "no group has that id"}, true
	case errors.Is(err, ErrNotFound), errors.Is(err, blobfs.ErrNotFound), errors.Is(err, sharing.ErrNotFound):
		return web.Problem{Status: http.StatusNotFound}, true
	case errors.Is(err, ErrForbidden):
		return web.Problem{Status: http.StatusForbidden}, true
	case errors.Is(err, sharing.ErrTreeChanged):
		return web.Problem{Status: http.StatusConflict, Detail: "the item, or a directory above it, changed since the page before; list from the start again"}, true
	case errors.Is(err, lists.ErrCursor), errors.Is(err, sharing.ErrCursor), errors.Is(err, groups.ErrCursor):
		return web.Problem{Status: http.StatusBadRequest, Detail: "the cursor doesn't continue this list"}, true
	case errors.Is(err, lists.ErrTooManyGrants):
		return web.Problem{Status: http.StatusConflict, Detail: "the caller holds more grants than a list takes"}, true
	case errors.Is(err, ErrUnanswered), errors.Is(err, lists.ErrUnanswered):
		return web.Problem{Status: http.StatusServiceUnavailable, Detail: "the caller's access could not be checked"}, true
	case errors.Is(err, sharing.ErrUnanswered):
		return web.Problem{Status: http.StatusServiceUnavailable, Detail: "the grants or the members could not be read"}, true
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, sqlate.ErrConnectionFailed):
		return web.Problem{Status: http.StatusServiceUnavailable}, true
	}
	return web.Problem{}, false
}
