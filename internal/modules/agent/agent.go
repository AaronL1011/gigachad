// Package agent is the agent battery: an assistant that works the app through
// the same catalog as its UI, and a door for agents you bring yourself.
//
// Two kinds of connection, both configuration rather than code:
//
//   - Models. The assistant talks to any model endpoint in kernel.Models: a local
//     server (Ollama, LM Studio, llama.cpp, vLLM) or a hosted API (OpenAI,
//     Anthropic, OpenRouter, Gemini, Groq, …), set with APP_LLM_* (llm.FromEnv).
//     Several can be connected; people pick one per conversation.
//   - Agents. Any MCP client (Claude, Cursor, an agent SDK, a script) connects to
//     /mcp with a key someone creates on the Connections page. It acts as them,
//     with their rights, read-only or read-write.
//
// Tools come from the catalog. Every action and query declared with
// catalog.Agent(...) is a tool, with its JSON Schema, doc and authorization:
//
//	catalog.DefineAction(c, "notes.create.v1", h.create, catalog.Agent(catalog.Direct))
//	catalog.DefineAction(c, "notes.delete.v1", h.delete, catalog.Agent(catalog.Confirm))
//	catalog.DefineQuery(c, "notes.list.v1", h.list, catalog.Agent(catalog.Direct))
//
// Direct tools run when an agent calls them; Confirm tools become proposals the
// person approves or declines; everything else is invisible to agents. A query
// whose result is a templ.Component is a view: the assistant shows it in the
// conversation, and it re-renders with current data.
//
// Conversations are event-sourced like everything else: each step of a run
// (the model's reply, each tool result, each proposal and decision) is an event,
// and a reactor takes the next step after each commit. So runs survive restarts,
// run once per cluster, stream to every tab of their owner (and nobody else's),
// and leave an audit trail in which every change an agent made is marked with
// the agent (catalog.Envelope.Agent).
//
// Remove it by deleting this folder and its line in internal/app/app.go.
package agent

import (
	"context"
	"embed"
	"io/fs"
	"net/http"
	"strconv"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/jobs"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm/fake"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
	"github.com/aaronl1011/bootstrap-template/internal/platform/reactor"
	"github.com/aaronl1011/bootstrap-template/internal/ui"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Channel carries conversations. It's private: each person's stream gets only
// their own threads.
const Channel = "agent"

// Paths.
const (
	Path            = "/assistant"
	ConnectionsPath = "/assistant/connections"
	RoutinesPath    = "/assistant/routines"
	MCPPath         = "/mcp"
)

// Options tune the assistant. Module reads them from settings:
//
//	APP_AGENT_NAME          what it's called, and how its changes are marked (default "assistant")
//	APP_AGENT_INSTRUCTIONS  added to the system prompt: what this app is, house rules
//	APP_AGENT_MAX_STEPS     model turns per question before it stops (default 12)
//	APP_AGENT_TIMEOUT       per model turn (default 2m)
type Options struct {
	Name         string
	Instructions string
	MaxSteps     int
	Timeout      time.Duration
	History      int // characters of conversation sent to the model (default 60 000)
	MaxTokens    int // per reply (0 = the endpoint's default)
	Concurrency  int // steps run at once per node (default 8)
}

func (o Options) withDefaults() Options {
	if o.Name == "" {
		o.Name = "assistant"
	}
	if o.MaxSteps <= 0 {
		o.MaxSteps = 12
	}
	if o.Timeout <= 0 {
		o.Timeout = 2 * time.Minute
	}
	if o.History <= 0 {
		o.History = 60_000
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 8
	}
	return o
}

// Module installs the agent battery, configured from settings.
func Module() kernel.Module {
	return kernel.ModuleFunc{ID: "agent", Fn: func(k *kernel.Kernel) error {
		o := Options{Name: k.Config.Get("APP_AGENT_NAME", ""), Instructions: k.Config.Get("APP_AGENT_INSTRUCTIONS", "")}
		o.MaxSteps, _ = strconv.Atoi(k.Config.Get("APP_AGENT_MAX_STEPS", ""))
		o.Timeout, _ = time.ParseDuration(k.Config.Get("APP_AGENT_TIMEOUT", ""))
		return install(k, o)
	}}
}

// ModuleWith installs it with explicit options (tests, or an app that sets them in code).
func ModuleWith(o Options) kernel.Module {
	return kernel.ModuleFunc{ID: "agent", Fn: func(k *kernel.Kernel) error { return install(k, o) }}
}

type battery struct {
	k  *kernel.Kernel
	q  *store.Queries
	tb *toolbox
	r  *runner
	o  Options
}

func install(k *kernel.Kernel, o Options) error {
	o = o.withDefaults()
	sub, _ := fs.Sub(migrations, "migrations")
	k.DB.Migrations("agent", sub)

	// With nothing configured, development gets a stand-in model, so the
	// assistant works (and says how to connect a real one) from the first run.
	if len(k.Models.Endpoints()) == 0 && k.Config.Dev() {
		k.Models.Add(llm.Endpoint{Name: "dev", API: llm.Fake, Model: "stand-in"}, fake.Dev())
	}

	q := store.New(k.DB.R)
	tb := &toolbox{cat: k.Catalog, d: k.Actions, log: k.Log}
	b := &battery{k: k, q: q, tb: tb, o: o}
	b.r = &runner{
		q: q, d: k.Actions, tb: tb, models: k.Models, hub: k.Stream, opts: o, log: k.Log,
		app:   k.Config.Get("APP_NAME", k.Brand.Name),
		roles: func() identity.Roles { return k.Roles },
		users: func() identity.Directory { return k.Users },
		proj:  k.Projector, inflight: map[string]context.CancelFunc{},
		head: func(ctx context.Context) (uint64, error) { return k.Events.LastSeq(ctx) },
	}

	k.OnStart(func(context.Context) error { return tb.load() }) // every module has registered by now
	register(k.Catalog, &handlers{q: q, models: k.Models})
	project(k.Projector)
	k.Stream.Private(Channel)
	b.live()

	// Each committed step triggers the next, once per cluster. A step holds its
	// worker while the model replies, so they run several at a time.
	opts := []reactor.Option{reactor.Concurrency(o.Concurrency), reactor.Timeout(3*o.Timeout + time.Minute)}
	step := func(ctx context.Context, m catalog.Meta) error { return b.r.step(ctx, m) }
	reactor.On(k.Reactors, "agent-asked", func(ctx context.Context, e catalog.Event[Asked]) error { return step(ctx, e.Meta) }, opts...)
	reactor.On(k.Reactors, "agent-replied", func(ctx context.Context, e catalog.Event[Replied]) error { return step(ctx, e.Meta) }, opts...)
	reactor.On(k.Reactors, "agent-tool-ran", func(ctx context.Context, e catalog.Event[ToolRan]) error { return step(ctx, e.Meta) }, opts...)
	reactor.On(k.Reactors, "agent-decided", func(ctx context.Context, e catalog.Event[Decided]) error { return step(ctx, e.Meta) }, opts...)
	reactor.On(k.Reactors, "agent-retried", func(ctx context.Context, e catalog.Event[RunRetried]) error { return step(ctx, e.Meta) }, opts...)
	// A stop or delete cancels the step in flight, on whichever node runs it.
	projection.AfterCommit(k.Projector, func(_ context.Context, e catalog.Event[RunEnded]) {
		if e.Data.Status == EndStopped {
			b.r.cancel(e.Tenant, e.Aggregate)
		}
	})
	projection.AfterCommit(k.Projector, func(_ context.Context, e catalog.Event[ThreadDeleted]) { b.r.cancel(e.Tenant, e.Aggregate) })

	// Routines: a reactor keeps each one's schedule in step; each firing is a job.
	reactor.On(k.Reactors, "agent-routine-set", func(ctx context.Context, e catalog.Event[RoutineSet]) error { return b.syncRoutine(ctx, e.Meta) })
	reactor.On(k.Reactors, "agent-routine-removed", func(ctx context.Context, e catalog.Event[RoutineRemoved]) error { return b.syncRoutine(ctx, e.Meta) })
	jobs.Define(k.Jobs, "agent.routine_due.v1", b.due, jobs.Retries(3), jobs.Timeout(time.Minute))

	member := func(fn http.HandlerFunc) http.Handler { return k.RequireMember(fn) }
	k.Handle("GET "+Path, member(b.index))
	k.Handle("GET "+Path+"/{id}", member(b.thread))
	k.Handle("GET "+ConnectionsPath, member(b.connections))
	k.Handle("GET "+RoutinesPath, member(b.routines))
	k.Handle("POST "+ConnectionsPath+"/keys", member(b.createKey))
	k.Handle("POST "+MCPPath, http.HandlerFunc(b.mcp))
	k.Handle("GET "+MCPPath, http.HandlerFunc(mcpNoStream))
	k.Handle("DELETE "+MCPPath, http.HandlerFunc(mcpNoStream))

	k.AddCommand(ui.Command{Label: "Ask the " + o.Name, Href: Path, Group: "Go to", Keywords: "assistant agent ai chat",
		If: func(p identity.Principal) bool { return p.InTenant() }})
	k.AddCommand(ui.Command{Label: "Routines", Href: RoutinesPath, Group: "Go to", Keywords: "assistant schedule cron recurring automation",
		If: func(p identity.Principal) bool { return p.InTenant() }})
	k.AddCommand(ui.Command{Label: "Agent connections", Href: ConnectionsPath, Group: "Go to", Keywords: "assistant mcp api key model",
		If: func(p identity.Principal) bool { return p.InTenant() }})
	return nil
}
