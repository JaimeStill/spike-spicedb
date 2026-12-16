package service

import (
	"context"
	"io"
	"log/slog"

	"github.com/standards-lab/go-core/event"
	"github.com/standards-lab/go-core/graph"
	"github.com/standards-lab/go-core/lifecycle"
	"github.com/standards-lab/go-core/reactor"
	"github.com/standards-lab/go-database"
	"github.com/standards-lab/go-messaging/outbox"
	"github.com/standards-lab/go-web-sdk"

	access "github.com/JaimeStill/spike-spicedb/go-access"
	accesspg "github.com/JaimeStill/spike-spicedb/go-access/postgres"
	"github.com/JaimeStill/spike-spicedb/internal/changes"
	"github.com/JaimeStill/spike-spicedb/internal/groups"
	"github.com/JaimeStill/spike-spicedb/internal/identity"
	"github.com/JaimeStill/spike-spicedb/internal/items"
	"github.com/JaimeStill/spike-spicedb/internal/lists"
	"github.com/JaimeStill/spike-spicedb/internal/settings"
	"github.com/JaimeStill/spike-spicedb/internal/sharing"
	"github.com/JaimeStill/spike-spicedb/internal/sweeper"
	"github.com/JaimeStill/spike-spicedb/internal/tree"
)

// App is the service as a dependency graph, with the [Nodes] that name its
// parts.
type App struct {
	graph *graph.Graph
	nodes Nodes
	ran   bool
}

// Nodes holds one handle per node of the App's graph, and Reactors, the group
// of what runs beside the server. Each node is named for its field, the words
// lowercased and spaced, and a startup or shutdown failure carries that name.
type Nodes struct {
	Config *graph.Node[*settings.Service]
	Writer *graph.Node[io.Writer]

	LifecycleConfig *graph.Node[lifecycle.Config]
	Logger          *graph.Node[*slog.Logger]
	Database        *graph.Node[*database.DB]
	AccessProvider  *graph.Node[*AccessProvider]
	Authority       *graph.Node[*access.Authority]
	Inspector       *graph.Node[*access.Inspector]
	Relationships   *graph.Node[*access.Relationships]
	Outbox          *graph.Node[*outbox.Outbox]
	Recorder        *graph.Node[*changes.Recorder]

	Tree       *graph.Node[*tree.Service]
	Applier    *graph.Node[*accesspg.Applier]
	Changes    *graph.Node[*changes.Service]
	Lists      *graph.Node[*lists.Service]
	Groups     *graph.Node[*groups.Service]
	Sharing    *graph.Node[*sharing.Service]
	Items      *graph.Node[*items.Service]
	Statements *graph.Node[*Statements]

	Reactors     *graph.Group
	Relay        *graph.Node[*reactor.Reactor[event.Event]]
	Sweeper      *graph.Node[*sweeper.Sweeper]
	GroupSweeper *graph.Node[*sweeper.Sweeper]

	DevelopmentCallers *graph.Node[*identity.Development]
	Readiness          *graph.Node[*lifecycle.Readiness]
	Router             *graph.Node[*web.Router]
	Server             *graph.Node[*web.Server]
}

// New describes the service over cfg and the writer its log goes to. It
// constructs nothing and can't fail; [App.Run] builds.
func New(cfg *settings.Service, w io.Writer) *App {
	a := &App{graph: graph.New()}
	a.nodes.Config = a.graph.Value("config", cfg)
	a.nodes.Writer = a.graph.Value("writer", w)
	defineInfrastructure(a.graph, &a.nodes)
	defineDomain(a.graph, &a.nodes)
	defineReactors(a.graph, &a.nodes)
	defineServer(a.graph, &a.nodes)
	return a
}

// Graph returns the graph [App.Run] builds from, so a caller can replace or
// observe a node before the run.
func (a *App) Graph() *graph.Graph { return a.graph }

// Nodes returns the handles on the graph's nodes.
func (a *App) Nodes() Nodes { return a.nodes }

// Roots returns the nodes a build of the whole service starts from: the
// server, which reaches what it serves, and the statements and the reactors,
// which nothing uses and the server waits for.
func (a *App) Roots() []graph.Ref {
	return []graph.Ref{a.nodes.Server, a.nodes.Statements, a.nodes.Reactors}
}

// Run runs the service until ctx ends, and returns the process's exit code.
// It returns 0 after a clean shutdown, and 1 when a startup step, the running
// server, or the shutdown fails, with the failing node named in the log, or
// on stderr when the graph doesn't build. A second Run panics.
func (a *App) Run(ctx context.Context, stderr io.Writer) int {
	if a.ran {
		panic("service: Run called twice; an App runs once")
	}
	a.ran = true
	return web.Service{
		Graph:           a.graph,
		LifecycleConfig: a.nodes.LifecycleConfig,
		Logger:          a.nodes.Logger,
		Server:          a.nodes.Server,
		Roots:           a.Roots(),
	}.Run(ctx, stderr)
}
