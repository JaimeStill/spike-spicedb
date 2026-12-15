//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"
	"uuid"

	v1 "github.com/authzed/authzed-go/proto/authzed/api/v1"
	authzed "github.com/authzed/authzed-go/v1"
	"github.com/standards-lab/blobfs"
	"github.com/standards-lab/go-core/process/processtest"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-database/postgres"
	"github.com/standards-lab/sqlate/postgres/pgtest"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/internal/dataset"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
	"github.com/JaimeStill/spike-spicedb/schema"
)

const (
	task     = "test:integration"
	adminDSN = "SPIKE_DATABASE_ADMIN_DSN"
	failsafe = 30 * time.Second
)

var (
	client   *authzed.Client
	provider *spicedb.Client
	db       *database.DB
	records  *tree.Service
)

func TestMain(m *testing.M) {
	if err := open(context.Background()); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "integration:", err)
		os.Exit(1)
	}
	processtest.Main(m, "./cmd/service")
}

func open(ctx context.Context) error {
	cfg, err := settings.Load(task, database.Config{})
	if err != nil {
		return err
	}
	if err := os.Setenv(adminDSN, dsn(cfg.Database)); err != nil {
		return err
	}
	if provider, err = spicedb.New(cfg.SpiceDBEndpoint, cfg.SpiceDBKey); err != nil {
		return err
	}
	if err := provider.WriteSchema(ctx, schema.Text); err != nil {
		return errors.Join(err, closeAll())
	}
	if client, err = connect(cfg.SpiceDBEndpoint, cfg.SpiceDBKey); err != nil {
		return errors.Join(fmt.Errorf("open the direct client: %w", err), closeAll())
	}
	if db, err = postgres.New(cfg.Database); err != nil {
		return errors.Join(fmt.Errorf("open PostgreSQL: %w", err), closeAll())
	}
	if err := db.Start(ctx); err != nil {
		return errors.Join(fmt.Errorf("open PostgreSQL: %w", err), closeAll())
	}
	if records, err = tree.New(db.Conn()); err != nil {
		return errors.Join(fmt.Errorf("open the tree: %w", err), closeAll())
	}
	if err := records.Start(ctx); err != nil {
		return errors.Join(fmt.Errorf("open the tree: %w", err), closeAll())
	}
	return nil
}

func closeAll() error {
	var errs []error
	if db != nil {
		errs = append(errs, db.Shutdown(context.Background()))
	}
	if client != nil {
		errs = append(errs, client.Close())
	}
	if provider != nil {
		errs = append(errs, provider.Close())
	}
	return errors.Join(errs...)
}

func dsn(cfg database.Config) string {
	query := url.Values{}
	for name, value := range cfg.Options {
		query.Set(name, value)
	}
	return (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(cfg.User, cfg.Password),
		Host:     net.JoinHostPort(cfg.Host, strconv.Itoa(*cfg.Port)),
		Path:     "/" + cfg.Name,
		RawQuery: query.Encode(),
	}).String()
}

func createDatabase(t *testing.T) (settings.Settings, *sql.DB) {
	t.Helper()
	cfg, err := settings.Load(task, database.Config{})
	if err != nil {
		t.Fatal(err)
	}
	created := pgtest.Create(t, adminDSN, "spike")
	if err := created.Pool.QueryRowContext(t.Context(), "SELECT current_database()").Scan(&cfg.Database.Name); err != nil {
		t.Fatalf("read the database's name: %v", err)
	}
	pool, err := postgres.New(cfg.Database)
	if err != nil {
		t.Fatalf("open PostgreSQL: %v", err)
	}
	t.Cleanup(func() {
		if err := pool.Shutdown(context.Background()); err != nil {
			t.Errorf("close PostgreSQL: %v", err)
		}
	})
	if err := pool.Start(t.Context()); err != nil {
		t.Fatalf("start PostgreSQL: %v", err)
	}
	return cfg, pool.Conn()
}

func openTree(t *testing.T) (*tree.Service, *sql.DB) {
	t.Helper()
	_, pool := createDatabase(t)
	opened, err := tree.New(pool)
	if err != nil {
		t.Fatalf("open the tree: %v", err)
	}
	if err := opened.Start(t.Context()); err != nil {
		t.Fatalf("open the tree: %v", err)
	}
	return opened, pool
}

func connect(endpoint, key string) (*authzed.Client, error) {
	return authzed.NewClient(endpoint,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(presharedKey(key)),
	)
}

type presharedKey string

func (k presharedKey) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(k)}, nil
}

func (presharedKey) RequireTransportSecurity() bool { return false }

type importer struct {
	client *spicedb.Client
}

func (i importer) Import(ctx context.Context, relationships []access.Relationship) (dataset.Imported, error) {
	imported, err := i.client.Import(ctx, relationships)
	return dataset.Imported(imported), err
}

func zedToken(token string) *v1.ZedToken {
	return &v1.ZedToken{Token: token}
}

func atLeast(token *v1.ZedToken) access.Freshness {
	return access.AtLeast(token.Token)
}

func newID() string {
	return uuid.New().String()
}

func write(t *testing.T, relationships ...*v1.Relationship) *v1.ZedToken {
	t.Helper()
	return update(t, relationships, nil)
}

func now(t *testing.T) *v1.ZedToken {
	t.Helper()
	return write(t, relate(directory(blobfs.RootID), "viewer", user(newID())))
}

func remove(t *testing.T, relationships ...*v1.Relationship) *v1.ZedToken {
	t.Helper()
	return update(t, nil, relationships)
}

func update(t *testing.T, touched, deleted []*v1.Relationship) *v1.ZedToken {
	t.Helper()
	var updates []*v1.RelationshipUpdate
	for _, r := range deleted {
		updates = append(updates, &v1.RelationshipUpdate{Operation: v1.RelationshipUpdate_OPERATION_DELETE, Relationship: r})
	}
	for _, r := range touched {
		updates = append(updates, &v1.RelationshipUpdate{Operation: v1.RelationshipUpdate_OPERATION_TOUCH, Relationship: r})
	}
	response, err := client.WriteRelationships(t.Context(), &v1.WriteRelationshipsRequest{Updates: updates})
	if err != nil {
		t.Fatalf("touch %d relationships and delete %d: %v", len(touched), len(deleted), err)
	}
	return response.WrittenAt
}

type outcome int

const (
	allowed outcome = iota
	refused
	tooDeep
)

func (o outcome) String() string {
	switch o {
	case allowed:
		return "allowed"
	case refused:
		return "refused"
	case tooDeep:
		return "depth exceeded"
	}
	return fmt.Sprintf("outcome(%d)", int(o))
}

func ask(t *testing.T, freshness *v1.ZedToken, subject *v1.SubjectReference, permission string, resource *v1.ObjectReference) outcome {
	t.Helper()
	response, err := client.CheckPermission(t.Context(), &v1.CheckPermissionRequest{
		Consistency: &v1.Consistency{
			Requirement: &v1.Consistency_AtLeastAsFresh{AtLeastAsFresh: freshness},
		},
		Resource:   resource,
		Permission: permission,
		Subject:    subject,
	})
	if depthExceeded(err) {
		return tooDeep
	}
	if err != nil {
		t.Fatalf("check %s on %s:%s: %v", permission, resource.ObjectType, resource.ObjectId, err)
	}
	switch response.Permissionship {
	case v1.CheckPermissionResponse_PERMISSIONSHIP_HAS_PERMISSION:
		return allowed
	case v1.CheckPermissionResponse_PERMISSIONSHIP_NO_PERMISSION:
		return refused
	}
	t.Fatalf("check %s on %s:%s: permissionship %v", permission, resource.ObjectType, resource.ObjectId, response.Permissionship)
	return refused
}

func depthExceeded(err error) bool {
	s, ok := status.FromError(err)
	if !ok || s.Code() != codes.FailedPrecondition {
		return false
	}
	for _, detail := range s.Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok &&
			info.Reason == v1.ErrorReason_ERROR_REASON_MAXIMUM_DEPTH_EXCEEDED.String() {
			return true
		}
	}
	return false
}

func relate(resource *v1.ObjectReference, relation string, subject *v1.SubjectReference) *v1.Relationship {
	return &v1.Relationship{Resource: resource, Relation: relation, Subject: subject}
}

func directory(id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: "directory", ObjectId: id}
}

func file(id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: "file", ObjectId: id}
}

func group(id string) *v1.ObjectReference {
	return &v1.ObjectReference{ObjectType: "group", ObjectId: id}
}

func user(id string) *v1.SubjectReference {
	return &v1.SubjectReference{Object: &v1.ObjectReference{ObjectType: "user", ObjectId: id}}
}

func itself(o *v1.ObjectReference) *v1.SubjectReference {
	return &v1.SubjectReference{Object: o}
}

func members(id string) *v1.SubjectReference {
	return &v1.SubjectReference{Object: group(id), OptionalRelation: "member"}
}

type party struct {
	name string
	ref  *v1.SubjectReference
}

func someone(name string) party {
	return party{name: name, ref: user(newID())}
}

func expect(t *testing.T, freshness *v1.ZedToken, who party, permission string, want outcome, resources ...*v1.ObjectReference) {
	t.Helper()
	for _, r := range resources {
		if got := ask(t, freshness, who.ref, permission, r); got != want {
			t.Errorf("%s, %s on %s %s: %v, want %v", who.name, permission, r.ObjectType, r.ObjectId, got, want)
		}
	}
}

func inheriting(d, above *v1.ObjectReference) []*v1.Relationship {
	return []*v1.Relationship{relate(d, "parent", itself(above)), relate(d, "access_parent", itself(above))}
}

func placed(item, above *v1.ObjectReference) []*v1.Relationship {
	return []*v1.Relationship{relate(item, "parent", itself(above))}
}
