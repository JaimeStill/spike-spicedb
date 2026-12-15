package measure

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/standards-lab/blobfs"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	"github.com/JaimeStill/spike-spicedb/go-access/spicedb"
	"github.com/JaimeStill/spike-spicedb/internal/dataset"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
	"github.com/JaimeStill/spike-spicedb/schema"
)

// Seed is the seed of the measured dataset, generated with dataset's
// default Options.
const Seed = 20261215

// Runs is how many timed runs each measure takes per reader, after one
// warm-up run that is not counted.
const Runs = 20

// Run loads the dataset, measures every reader, and writes the results
// table and the verdict to stdout and an error to stderr. It returns 0
// when the verdict holds, and 1 otherwise.
func Run(ctx context.Context, stdout, stderr io.Writer) int {
	passed, err := run(ctx, stdout, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "measure:", err)
		return 1
	}
	if !passed {
		return 1
	}
	return 0
}

func run(ctx context.Context, stdout, progress io.Writer) (passed bool, err error) {
	cfg, err := loadConfig()
	if err != nil {
		return false, err
	}
	records, err := tree.New(ctx, cfg.databaseDSN)
	if err != nil {
		return false, fmt.Errorf("open the tree: %w", err)
	}
	defer func() { err = errors.Join(err, records.Close()) }()
	provider, err := spicedb.New(cfg.spicedbEndpoint, cfg.spicedbKey)
	if err != nil {
		return false, fmt.Errorf("open the access authority: %w", err)
	}
	defer func() { err = errors.Join(err, provider.Close()) }()
	if err := provider.WriteSchema(ctx, schema.Text); err != nil {
		return false, err
	}
	authority := access.New(provider)
	lister, err := lists.New(records.DB(), authority)
	if err != nil {
		return false, err
	}
	if err := lister.Verify(ctx); err != nil {
		return false, fmt.Errorf("verify the list statements: %w", err)
	}

	d, err := dataset.New(Seed, dataset.Options{})
	if err != nil {
		return false, err
	}
	if err := environment(stdout); err != nil {
		return false, err
	}
	started := time.Now()
	loaded, err := d.Load(ctx, records, importer{provider}, dataset.LoadOptions{})
	if err != nil {
		return false, fmt.Errorf("load the dataset: %w", err)
	}
	if err := current(ctx, authority, d.RootReader.User); err != nil {
		return false, err
	}
	if _, err := fmt.Fprintf(stdout, "Dataset: seed %d, dataset's default Options: %s items (%s directories, %s restricted; %s files), %s users, %s groups, %s grants; loaded in %s\n",
		d.Seed, count(len(d.Directories)+len(d.Files)), count(len(d.Directories)), count(restrictedCount(d)), count(len(d.Files)),
		count(len(d.Users)), count(len(d.Groups)), count(len(d.Grants)), time.Since(started).Round(time.Second)); err != nil {
		return false, err
	}
	if _, err := fmt.Fprintf(stdout, "Search term: %q, in %s of the %s names\n\n",
		Term, count(matching(d, Term)), count(len(d.Directories)+len(d.Files))); err != nil {
		return false, err
	}

	root, err := records.Directory(ctx, blobfs.RootID)
	if err != nil {
		return false, fmt.Errorf("read the root: %w", err)
	}
	s := session{authority: authority, lister: lister, data: d, loaded: loaded, progress: progress, rootName: root.Name}
	v, err := s.verdict(ctx)
	if err != nil {
		return false, err
	}
	rows, err := s.measureAll(ctx)
	if err != nil {
		return false, err
	}
	if _, err := fmt.Fprintf(stdout, "Each measure: one warm-up run per reader, not counted, then %d runs, under minimize_latency\n\n", Runs); err != nil {
		return false, err
	}
	if err := WriteTable(stdout, rows); err != nil {
		return false, err
	}
	if err := v.write(stdout); err != nil {
		return false, err
	}
	return v.holds(), nil
}

type importer struct {
	client *spicedb.Client
}

func (i importer) Import(ctx context.Context, relationships []access.Relationship) (dataset.Imported, error) {
	imported, err := i.client.Import(ctx, relationships)
	return dataset.Imported(imported), err
}

func environment(out io.Writer) error {
	_, err := fmt.Fprintf(out, "Environment: %d CPUs, %s\n", runtime.NumCPU(), time.Now().Format(time.DateOnly))
	return err
}

func current(ctx context.Context, authority *access.Authority, rootReader string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	view := access.Evaluation{
		Subject:  user(rootReader),
		Action:   access.Action{Name: "view"},
		Resource: access.Resource{Type: "directory", ID: blobfs.RootID},
	}
	for {
		seen, err := authority.Evaluate(ctx, access.Freshness{}, view)
		if err != nil {
			return fmt.Errorf("wait for minimize_latency to see the load: %w", err)
		}
		if seen {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for minimize_latency to see the load: %w", ctx.Err())
		case <-poll.C:
		}
	}
}

func restrictedCount(d dataset.Dataset) int {
	n := 0
	for _, dir := range d.Directories {
		if dir.Restricted {
			n++
		}
	}
	return n
}

func matching(d dataset.Dataset, term string) int {
	n := 0
	for _, dir := range d.Directories {
		if strings.Contains(baseName(dir.Path), term) {
			n++
		}
	}
	for _, f := range d.Files {
		if strings.Contains(baseName(f.Path), term) {
			n++
		}
	}
	return n
}

func baseName(p string) string {
	return p[strings.LastIndex(p, "/")+1:]
}

type config struct {
	databaseDSN     string
	spicedbEndpoint string
	spicedbKey      string
}

func loadConfig() (config, error) {
	var cfg config
	var errs []error
	for _, v := range []struct {
		name  string
		value *string
	}{
		{"DATABASE_DSN", &cfg.databaseDSN},
		{"SPICEDB_ENDPOINT", &cfg.spicedbEndpoint},
		{"SPICEDB_KEY", &cfg.spicedbKey},
	} {
		*v.value = os.Getenv(v.name)
		if *v.value == "" {
			errs = append(errs, fmt.Errorf("%s is not set; run through `mise run measure`", v.name))
		}
	}
	return cfg, errors.Join(errs...)
}
