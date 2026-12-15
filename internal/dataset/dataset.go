package dataset

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"uuid"
)

// MaxDepth is the deepest level a directory may sit at, the root being
// level 0: the spike's cap on directory levels.
const MaxDepth = 32

// Relations are the grant relations, as Grant.Relation names them.
var Relations = []string{"viewer", "editor", "owner"}

// Options sizes a Dataset. The zero value of each field selects its
// default.
type Options struct {
	// Items is how many directories and files the tree holds below the
	// root. The default is 100,000.
	Items int
	// FilesPerDirectory is how many files the tree holds for each
	// directory. The default is 9.
	FilesPerDirectory int
	// Depth is the deepest level a directory sits at, at most MaxDepth.
	// The default is 12.
	Depth int
	// Restricted is how many directories are restricted. The default is one
	// in 20 of the directories.
	Restricted int
	// Users is how many users hold grants and memberships, beside the named
	// readers. The default is 1,000.
	Users int
	// Groups is how many groups those users form, nested up to three deep.
	// The default is 100.
	Groups int
	// Grants is how many grants those users and groups hold. The default is
	// one for every 10 items.
	Grants int
	// Readers lists the named readers' grant counts. The default is 1, 100,
	// 1,000, and 10,000.
	Readers []int
}

// Dataset is a generated tree, its users and groups, and its grants.
type Dataset struct {
	Seed uint64
	// Directories lists every directory below the root, each after its
	// parent.
	Directories []Directory
	Files       []File
	Users       []string
	Groups      []Group
	Grants      []Grant
	// Readers lists the named readers, in the order of Options.Readers.
	Readers []Reader
	// RootReader holds viewer on the root, and no other grant.
	RootReader Reader
}

// Directory is a directory by path, and whether it is restricted.
type Directory struct {
	Path       string
	Restricted bool
}

// File is a file by path, with its id.
type File struct {
	Path string
	ID   string
}

// Group is a group by id, with the users and the groups it holds as
// members.
type Group struct {
	ID     string
	Users  []string
	Groups []string
}

// Subject is who a grant is to: the user with User, or every member of the
// group with Group. Exactly one is set.
type Subject struct {
	User  string
	Group string
}

// Grant gives Subject one of Relations on the directory or file at Path.
type Grant struct {
	Path     string
	Relation string
	Subject  Subject
}

// Reader is a named reader: the user with User, which holds Grants grants,
// each to Subject. Through lists the groups between the user and Subject's
// group, innermost first, and is empty for a direct grant.
type Reader struct {
	Name    string
	User    string
	Grants  int
	Subject Subject
	Through []string
}

func (o Options) withDefaults() Options {
	if o.Items == 0 {
		o.Items = 100_000
	}
	if o.FilesPerDirectory == 0 {
		o.FilesPerDirectory = 9
	}
	if o.Depth == 0 {
		o.Depth = 12
	}
	if o.Restricted == 0 {
		o.Restricted = max(1, o.Items/(o.FilesPerDirectory+1)/20)
	}
	if o.Users == 0 {
		o.Users = 1_000
	}
	if o.Groups == 0 {
		o.Groups = 100
	}
	if o.Grants == 0 {
		o.Grants = max(1, o.Items/10)
	}
	if o.Readers == nil {
		o.Readers = []int{1, 100, 1_000, 10_000}
	}
	return o
}

func (o Options) validate() error {
	var errs []error
	for _, f := range []struct {
		name  string
		value int
	}{
		{"Items", o.Items}, {"FilesPerDirectory", o.FilesPerDirectory}, {"Depth", o.Depth},
		{"Restricted", o.Restricted}, {"Users", o.Users}, {"Groups", o.Groups}, {"Grants", o.Grants},
	} {
		if f.value < 0 {
			errs = append(errs, fmt.Errorf("the option %s is %d, below 0", f.name, f.value))
		}
	}
	if o.Depth > MaxDepth {
		errs = append(errs, fmt.Errorf("the depth %d is above MaxDepth, %d", o.Depth, MaxDepth))
	}
	if directories := o.Items / (o.FilesPerDirectory + 1); o.Restricted > directories {
		errs = append(errs, fmt.Errorf("%d restricted directories are more than the %d directories", o.Restricted, directories))
	}
	for _, n := range o.Readers {
		if n < 1 || n > o.Items {
			errs = append(errs, fmt.Errorf("a reader's %d grants are outside 1 to the %d items", n, o.Items))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("dataset: %w", err)
	}
	return nil
}

type generator struct {
	rng  *rand.Rand
	data Dataset
}

// New generates the Dataset for seed and opts. It fails when opts asks for
// more than the tree holds: more restricted directories than directories,
// or a reader with more grants than items.
func New(seed uint64, opts Options) (Dataset, error) {
	opts = opts.withDefaults()
	if err := opts.validate(); err != nil {
		return Dataset{}, err
	}
	g := generator{rng: rand.New(rand.NewPCG(seed, seed^0x5eed)), data: Dataset{Seed: seed}}
	items := g.tree(opts)
	g.restrict(opts.Restricted)
	g.people(opts.Users, opts.Groups)
	g.grants(items, opts.Grants)
	g.readers(items, opts.Readers)
	return g.data, nil
}

func (g *generator) id() string {
	var u uuid.UUID
	for i := range u {
		u[i] = byte(g.rng.Uint32())
	}
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return u.String()
}

func (g *generator) tree(opts Options) []string {
	count := opts.Items / (opts.FilesPerDirectory + 1)
	paths, levels := []string{"/"}, []int{0}
	open := []int{0}
	for i := 1; i <= count; i++ {
		parent := open[g.rng.IntN(len(open))]
		p, level := path.Join(paths[parent], fmt.Sprintf("d%d", i)), levels[parent]+1
		paths, levels = append(paths, p), append(levels, level)
		if level < opts.Depth {
			open = append(open, i)
		}
		g.data.Directories = append(g.data.Directories, Directory{Path: p})
	}
	items := slices.Clone(paths[1:])
	for i := 1; i <= opts.Items-count; i++ {
		p := path.Join(paths[g.rng.IntN(len(paths))], fmt.Sprintf("f%d.txt", i))
		g.data.Files = append(g.data.Files, File{Path: p, ID: g.id()})
		items = append(items, p)
	}
	return items
}

func (g *generator) restrict(count int) {
	for _, i := range g.rng.Perm(len(g.data.Directories))[:count] {
		g.data.Directories[i].Restricted = true
	}
}

func (g *generator) people(users, groups int) {
	for range users {
		g.data.Users = append(g.data.Users, g.id())
	}
	levels := make([]int, groups)
	for i := range groups {
		g.data.Groups = append(g.data.Groups, Group{ID: g.id()})
		if i == 0 {
			continue
		}
		if outer := g.rng.IntN(i); levels[outer] < 2 {
			levels[i] = levels[outer] + 1
			g.data.Groups[outer].Groups = append(g.data.Groups[outer].Groups, g.data.Groups[i].ID)
		}
	}
	for _, u := range g.data.Users {
		for _, i := range g.rng.Perm(groups)[:min(groups, g.rng.IntN(3))] {
			g.data.Groups[i].Users = append(g.data.Groups[i].Users, u)
		}
	}
}

func (g *generator) relation() string {
	switch n := g.rng.IntN(10); {
	case n < 6:
		return "viewer"
	case n < 9:
		return "editor"
	}
	return "owner"
}

func (g *generator) grants(items []string, count int) {
	given := map[Grant]bool{}
	for len(given) < count {
		var subject Subject
		if g.rng.IntN(10) < 3 {
			subject.Group = g.data.Groups[g.rng.IntN(len(g.data.Groups))].ID
		} else {
			subject.User = g.data.Users[g.rng.IntN(len(g.data.Users))]
		}
		grant := Grant{Path: items[g.rng.IntN(len(items))], Relation: g.relation(), Subject: subject}
		if !given[grant] {
			given[grant] = true
			g.data.Grants = append(g.data.Grants, grant)
		}
	}
}

func (g *generator) readers(items []string, counts []int) {
	for k, count := range counts {
		r := Reader{Name: fmt.Sprintf("reader %d, with %d grants", k+1, count), User: g.id(), Grants: count}
		r.Subject.User = r.User
		if k%2 == 1 {
			inner, outer := Group{ID: g.id(), Users: []string{r.User}}, Group{ID: g.id()}
			outer.Groups = []string{inner.ID}
			g.data.Groups = append(g.data.Groups, inner, outer)
			r.Subject, r.Through = Subject{Group: outer.ID}, []string{inner.ID, outer.ID}
		}
		for _, i := range g.rng.Perm(len(items))[:count] {
			g.data.Grants = append(g.data.Grants, Grant{Path: items[i], Relation: g.relation(), Subject: r.Subject})
		}
		g.data.Readers = append(g.data.Readers, r)
	}
	root := Reader{Name: "the root's viewer", User: g.id(), Grants: 1}
	root.Subject.User = root.User
	g.data.Grants = append(g.data.Grants, Grant{Path: "/", Relation: "viewer", Subject: root.Subject})
	g.data.RootReader = root
}
