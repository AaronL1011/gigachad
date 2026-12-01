<p align="center">
  <img src="./logo.png" alt="gigachad logo" width="128">
</p>

# gigachad bootstrap template

A hyper-minimal, performant, scalable web stack template. Go on the server, hypermedia
(htmx 4) on the client, vanilla web components where interaction quality demands it, and
every message a well-known, versioned Go struct. Save your agent burning tokens re-inventing the wheel,
gigachad can take 99% of ideas into production within hours.

The template ships mechanisms, not product features. Apps are generated from it and own
their copy. The only domain code here is `internal/app/example`, a small notes module that
exercises everything end to end (an app takes it out with one line; see
[the example module](docs/guides/new-app.md#the-example-module)). Run `make dev`, sign in (the link lands in
the dev mailbox at `/_dev/mail`), create a workspace, invite a second address and open
`/example` as both users. Then open `/assistant` and ask it to work the notes.

## Start an app

```sh
go run golang.org/x/tools/cmd/gonew@latest github.com/aaronl1011/bootstrap-template example.com/acme
cd acme && make init   # finishes the rename, generates, starts a git repository
make dev               # http://localhost:8080, with live reload
```

Requires Go (the right toolchain is fetched automatically from `go.mod`). Node is only
needed for `make check`, Chrome for `make e2e`. See [starting a new app](docs/guides/new-app.md)
and [adding a feature](docs/guides/adding-a-feature.md).

**Docs:** [architecture](docs/architecture.md) · [guides](docs/README.md) ·
[decisions](docs/decisions/) · [backlog](docs/backlog.md) · [changelog](CHANGELOG.md)

## How it's built

An app is a list of modules on a small kernel. Features and batteries register actions, events, projections
and routes with the kernel; batteries also fill its **ports** (who is asking, which tenant, how mail is sent),
so each one can be removed.

```mermaid
flowchart TB
    main["cmd/app<br/>kernel.Main(app.Modules()...)"]
    batteries["internal/modules: batteries<br/>(each one line to remove)<br/>telemetry · email<br/>ratelimit · auth<br/>tenancy · uploads<br/>agent"]
    features["internal/app: features<br/>home · example<br/>your modules"]
    subgraph platform["internal/platform: the kernel"]
        direction LR
        ports["ports<br/>Identify · Scope<br/>Roles · Users<br/>Mailer · Limiter · Files"]
        core["catalog · action · eventlog<br/>projection · stream<br/>reactor · jobs"]
        infra["bus: embedded NATS<br/>db: SQLite<br/>httpx · assets · i18n<br/>tracing · llm"]
    end
    main --> batteries
    main --> features
    batteries -- "fill" --> ports
    batteries -- "register" --> core
    features -- "register actions, events,<br/>projections, routes" --> core
    core -- "calls" --> ports
    core -- "runs on" --> infra
```

## How a change flows

```mermaid
flowchart LR
    tab["Browser tab<br/>htmx 4 · custom elements<br/>service worker + outbox"]
    subgraph node["Node: one Go binary"]
        ingress["decode + Validate()<br/>POST /a/{name}"] --> handler["handler<br/>read · Expect · Emit"]
        handler -- "append" --> log[("JetStream<br/>EVENTS log")]
        log --> work["reactors · jobs · agent<br/>once per cluster"]
        log --> proj["projector<br/>exactly once"] --> db[("SQLite<br/>projections")]
        proj --> hub["stream hub<br/>render once per channel"]
        handler -. "reads" .-> db
    end
    tab -- "action<br/>(form or JSON)" --> ingress
    hub -- "SSE: HTML partials<br/>to every tab" --> tab
    work -- "actions" --> ingress
```

The JetStream log is the source of truth; each node's SQLite is a projection of it, rebuilt by replaying.
[The architecture](docs/architecture.md#the-shape-of-a-change) has the same write step by step.

- **Typed everywhere:** actions and events are Go structs registered in the catalog.
  `make gen` derives `web/gen/catalog.ts` (TS types) and `web/gen/schema.json` (JSON Schema).
- **Read-your-writes:** an action answers only once this node's projections include it,
  so a redirect or the next read sees the change.
- **Idempotent:** an `Idempotency-Key` (or `_key` form field) makes retries and double
  submits harmless.
- **Resumable:** each page renders with its log cursor and the stream resumes right after
  it. Background tabs pause, and reconnects replay exactly what they missed.
- **Progressive:** every action form works without JavaScript (303 back to the page).
- **Authorized in one place:** each action declares who may run it
  (`catalog.Allow(roles...)`, `catalog.Internal()`, `catalog.RateLimit(n, per)`), checked
  the same way for forms, JSON and (later) the agent.

## Identity and tenancy

Two kernel ports, each filled by a removable battery:

- **Identify** (`auth`): who is asking. Passkeys first, magic links as the fallback and
  as email verification. Sessions live in NATS KV (`__Host-session` cookie over HTTPS),
  so any node serves any request and revoking a session works everywhere at once.
- **Scope** (`tenancy`): which tenant and role. Workspaces, roles (`owner`, `admin`,
  `member`, `viewer`), email invites accepted by signing in with the invited address,
  and a switcher. Every row, subject and stream is tenant-scoped. When a member's
  access changes, their open tabs reload under the new rules.

Without `auth`, everyone is one anonymous owner. Without `tenancy`, every user shares
the default tenant. Presence (`k.Presence.Online(ctx, tenant)`) works either way.

## Offline

Pages you've opened keep working offline, and changes to a **synced collection** show at
once, wait in an outbox while the network is away, and merge with everyone else's when
it's back. It's opt-in per action, and the example's notes list is the reference:

```go
catalog.DefineAction(c, "notes.rename.v1", h.rename, catalog.Offline(catalog.Update("notes", "note_id")))
```

```templ
<ul id="notes" data-collection="notes" data-order="rank">       // the items, in server order
  <li data-id={ id } data-title={ n.Title } data-done={ … } data-rank={ n.Rank }>
    <input name="title" value={ n.Title } data-bind="value:title"/>  // where each field shows
</ul>
@ui.Prototype("notes") { @Row(store.ListNotesRow{ID: ui.ProtoID}) }  // cloned for new items
```

```mermaid
flowchart LR
    subgraph browser["Browser"]
        direction TB
        page["page<br/>server markup + overlay"]
        outbox[("IndexedDB<br/>outbox")]
        sw["service worker<br/>precache · saved pages<br/>Background Sync"]
    end
    node["node"]

    page -- "1 apply at once,<br/>queue" --> outbox
    outbox -- "2 send in order<br/>(one sender: Web Lock)" --> node
    sw -. "send what's queued<br/>after the tab closed" .-> node
    node -- "3 SSE: the merged state" --> page
    sw -. "offline: the saved page" .-> page
```

- **Optimistic:** `catalog.Offline` actions (`Insert`, `Update`, `Delete`, `Move`) apply to
  the markup straight away, from htmx forms and from `post()` alike, and dim until confirmed.
  A refused change is undone with a toast, or with field errors back on its form.
- **Durable:** the outbox lives in IndexedDB, written by the page and the service worker,
  and is sent in order (a Web Lock across tabs) with each action's idempotency key. It's
  sent from any page of the same account and workspace, or by Background Sync after the
  tab has closed. Each change carries `Action-Scope`, so it never lands in another session.
- **Convergent:** each change carries `Action-Age`. The server turns that into a
  hybrid-logical-clock time (`internal/platform/hlc`, kept in the log as `Ev-Clock`), and
  handlers merge per field, last writer wins: `if !c.Newer(row.TitleClock) { return nil }`.
  Moves are fractional ranks, so concurrent reorders don't collide.
- **Rebased:** the page's markup is always the server's state. Before a stream swap
  touches a collection, pending changes come off; after it, they go back on top.
- **Offline pages:** the service worker (`web/sw/sw.ts`, at `/sw.js`; off in dev) precaches
  the hashed assets, serves pages network-first (with navigation preload), saving each one,
  and falls back to the saved copy or `/offline`. Responses marked `no-store` aren't saved,
  and saved pages are dropped on sign-out or a workspace switch.

## Agents

The agent battery (`internal/modules/agent`) gives every app an assistant that uses the
app the way its UI does, plus a door for agents you bring yourself. Both are configuration,
not code, and neither knows what the app is about: **tools are the catalog.**

```go
direct, confirm := catalog.Agent(catalog.Direct), catalog.Agent(catalog.Confirm)
catalog.DefineAction(c, "notes.create.v1", h.create, direct)      // agents may just do it
catalog.DefineAction(c, "notes.delete.v1", h.delete, confirm)     // agents may only propose it
catalog.DefineQuery(c, "notes.find.v1", q.find, direct)           // a read: returns data
catalog.DefineQuery(c, "notes.show.v1", q.show, direct)           // a view: returns a templ.Component
```

```mermaid
flowchart LR
    ui["the UI<br/>forms · htmx · components"]
    subgraph agents["agents, acting as their person"]
        direction TB
        assistant["the assistant<br/>any model (APP_LLM_*)"]
        mcp["your agents<br/>MCP at /mcp, per-user key"]
    end
    proposal["proposal<br/>the person approves"]
    dispatcher["one dispatcher<br/>same policies · same validation<br/>same events"]
    ui --> dispatcher
    agents -- "Direct" --> dispatcher
    agents -- "Confirm" --> proposal
    proposal -- "approved" --> dispatcher
```

Anything without `catalog.Agent` is invisible to agents. Each tool's schema and description
come from the struct (`doc:` tags) and `catalog.Doc`, and calls go through the same
dispatcher, policies and validation as a form post. An agent acts as a person, with that
person's role (checked again at every step), and every event it causes is marked with it
(`Envelope.Agent`, e.g. `assistant` or `mcp:laptop`).

**Bring your own model.** Any endpoint that speaks the OpenAI Chat Completions or Anthropic
Messages API, local or hosted, set in the environment:

```sh
APP_LLM_URL=ollama     APP_LLM_MODEL=qwen3:8b                 # local: ollama, lmstudio, vllm, or any URL
APP_LLM_URL=http://localhost:8080/v1 APP_LLM_MODEL=any        # llama.cpp's llama-server, a gateway, …
APP_LLM_URL=anthropic  APP_LLM_MODEL=claude-sonnet-4-5        # hosted: + ANTHROPIC_API_KEY
APP_LLM_URL=openrouter APP_LLM_MODEL=qwen/qwen3-32b           # also openai, gemini, groq, mistral, deepseek, together, xai
APP_LLM_ENDPOINTS=fast APP_LLM_FAST_URL=groq APP_LLM_FAST_MODEL=…   # more, picked per conversation
```

`APP_LLM_KEY`, `APP_LLM_API` (`openai`/`anthropic`) and `APP_LLM_HEADERS` cover the rest.
A mistake fails at boot with a message saying what to set. Another API is one adapter:
`connect.Register("bedrock", newBedrock)`, then `APP_LLM_API=bedrock`. In dev with nothing
set, a stand-in model answers (`/tools`, `/<tool> {json}`) so the UI works from the first run.

**Bring your own agent.** Any MCP client (Claude, Cursor, an agent SDK, a script) connects
to `/mcp` (Streamable HTTP) with a key made on `/assistant/connections`, read-only or
read-write. Keys are stored hashed and revoked at once. What needs approval is filed as a
proposal in that key's own conversation, where the person approves or declines it.

**The assistant** (`/assistant`) is event-sourced like everything else. Each step (the
model's reply, each tool result, proposal and decision) is an event, and a reactor takes the
next step after each commit. So runs survive restarts, run once per cluster, stream token
by token to their owner's tabs only (a private channel, `Hub.Push`), and can be stopped,
retried and audited. Views render inside the conversation with current data. `make eval`
scores a real model on scenario cases (`agenteval`, beside each module in `eval_test.go`).

**Routines** (`/assistant/routines`) are the assistant on a schedule: what to do, and when
(cron, in a time zone). Each run is a new conversation, as its owner. Nobody is watching,
so a routine proposes every change, even ones the assistant may otherwise just make, and
the person decides when they look. "Run now" starts one by hand.

## Background work, files, languages and traces

**Jobs** (`k.Jobs`) run work now, later or on a schedule, once per cluster, with retries
and dead letters. There's no leader or poller: it's a JetStream work queue whose own
message schedules fire the delayed and repeating ones.

```go
jobs.Define(k.Jobs, "notes.remind.v1", h.remind, jobs.Retries(3))       // a Remind struct is the payload
k.Jobs.Enqueue(ctx, Remind{NoteID: n}, jobs.In(24*time.Hour), jobs.Tenant(t))
jobs.Repeat(k.Jobs, "nightly", jobs.Cron("0 3 * * *"), Cleanup{})       // declared in code
k.Jobs.Schedule(ctx, "digest:"+user, jobs.Cron("0 9 * * 1-5").In(tz), Digest{User: user})
```

**Uploads.** A file is an action field. htmx posts the form as multipart, each part is
streamed into the store once the action is authorized, and the handler gets a `blob.File`
(hash, name, sniffed type, size). Files are content-addressed per workspace and served to
its members only, at `/files/{hash}/{name}`:

```go
type AttachFile struct {
    NoteID id.ID     `json:"note_id"`
    File   blob.File `json:"file" accept:"image/*,application/pdf" max:"10MB"`
}
```

**Languages.** Strings live beside the code that shows them, in `messages/<locale>.json`
(`en` is the source; plurals are objects of forms). `make gen` turns them into typed methods:
`@msg.HistoryCount(n)` in templ, `i18n.T(ctx, msg.Delete())` for an attribute, and
`t("status.live")` in TS (from `web/messages`). Add a language by adding `de.json` files; the
build checks them against English. The footer gets a picker, the page its `lang` and `dir`,
and live updates are rendered in each tab's language.

**Traces.** Set `OTEL_EXPORTER_OTLP_ENDPOINT` and one trace follows a click through the
action, the event, the projection and every tab it streams to, plus jobs and model calls.
In development, `/_dev/traces` draws recent traces as a waterfall.

## Running as a cluster

Every node runs the same binary with its own SQLite, and their embedded NATS servers
form one JetStream cluster:

```mermaid
flowchart LR
    lb["any load balancer<br/>no sticky sessions"]
    subgraph node3["node 3"]
        app3["bin/app"] --- db3[("SQLite")]
        app3 --- nats3["NATS + JetStream"]
    end
    subgraph node2["node 2"]
        app2["bin/app"] --- db2[("SQLite")]
        app2 --- nats2["NATS + JetStream"]
    end
    subgraph node1["node 1"]
        app1["bin/app"] --- db1[("SQLite")]
        app1 --- nats1["NATS + JetStream"]
    end
    lb --> app3
    lb --> app2
    lb --> app1
    nats3 <-- "routes" --> nats2
    nats2 <-- "routes" --> nats1
```

Three settings turn a node into a cluster member:

```sh
APP_NATS_CLUSTER=10.0.0.1:6250                                # where this node listens for routes
APP_NATS_ROUTES=10.0.0.1:6250,10.0.0.2:6250,10.0.0.3:6250     # every node (this one may be listed)
APP_NATS_CLUSTER_SECRET=…                                     # the same on every node
```

Streams are kept on three nodes (`APP_NATS_REPLICAS`), so the cluster carries on when one
fails. `APP_NATS_URL` joins an external NATS cluster instead.

Put any load balancer in front: nodes need no sticky sessions. Read-your-writes follows
a short-lived `seen` cookie, so a page served by another node waits for your last write.
Streams resume from their cursor on whichever node they reach. Reactors, jobs, routines
and mail run once per cluster, and rate limits are shared.

`make cluster` runs three nodes on this machine behind a small load balancer at
`localhost:8080`; kill one and the app carries on. `make bench` measures one node and
then three, with SSE fan-out and actions per second (`cmd/loadgen`):

| On one laptop (12 cores, load generator included) | 1 node | 3 nodes (R3) |
|---|---|---|
| Open streams, every one receiving every event | 10,000 (54 KB each) | 9,000 (58 KB each) |
| 100 events at 10/s, 2.2 KB each: delivery p50 / p99 | 23 ms / 56 ms, none lost | 20 ms / 39 ms, none lost |
| Writes (64 writers, read-your-writes) | 10,900/s, p99 11 ms | 7,800/s, p99 32 ms |

Past about 100,000 deliveries per second the laptop's kernel runs out of socket buffers
(it holds both ends of every stream), so these numbers are a floor. More in
[the architecture](docs/architecture.md#clusters) and [deploying](docs/guides/deploying.md).

## UI kit

Server-rendered markup plus a few vanilla custom elements, all CSP-strict (no inline
script or style). Each works without JavaScript in its basic form.

| Piece | Use |
|-------|-----|
| `ui.ActionForm(action, attrs)` | in-place action post. `data-reset`, `data-close`, `hx-confirm="…"` (a dialog), ⌘/Ctrl+Enter in textareas; field errors land on their inputs |
| toasts | errors and `catalog.Success("…")` messages arrive as toasts (a flash after a no-JS post); `ui.ToastPartial` from a stream; `toast()` from script |
| `ui.Dialog`, `ui.Modal`, `ui.OpenModal(href)` | a server-rendered dialog over the page, or a page of its own without JS |
| command palette | ⌘K / Ctrl+K: `k.AddCommand` (places, filtered by role), `[data-command]` controls on the page, `k.AddSearch` providers |
| `data-hotkey="n"` | single-key shortcuts (ignored while typing or in a dialog) |
| `<sortable-list action=…>` | drag or keyboard reordering, saved as a fractional rank (`internal/platform/rank`), optimistic with rollback (queued offline if the action is) |

Viewers get `data-write` controls hidden and `data-readonly` ones inert.

## Writing a module

```sh
make new name=projects   # → internal/app/projects, wired in, generated and tested in seconds
```

It writes a live list module (create, rename, delete; streamed to every tab; tests),
adds it to `internal/app/app.go` and `sqlc.yaml`, runs `make gen` and its tests. Grow it
from there, using `internal/app/example` as the reference:

| File | Role |
|------|------|
| `catalog.go`   | action and event structs, `Validate()`, registration |
| `handle.go`    | deciders: read state, `Expect`, `Emit` (unit-tested with a fake reader) |
| `project.go`   | events → SQLite rows (`projection.On`) |
| `migrations/`  | `NNNN_name.sql`, applied at start |
| `queries.sql`  | sqlc queries → typed `store/` package (add the module to `sqlc.yaml`) |
| `views.templ`  | pages and stream partials (`<hx-partial>`) |
| `example.go`   | `Module()`: wiring, routes, `stream.On` renderers |

[Adding a feature](docs/guides/adding-a-feature.md) walks through a new action end to end.
`internal/platform/kerneltest` boots a real
kernel (embedded NATS, SQLite, HTTP) per test for end-to-end checks, and
`internal/modules/auth/authtest` signs test clients in as different users. Page routes
that need a workspace use `k.RequireMember(handler)`, and per-role markup differences use
CSS (`data-write` controls are hidden from viewers).

## Workflow

| Command        | What it does |
|----------------|--------------|
| `make init`    | After gonew: finish the rename, generate, start a git repository |
| `make dev`     | Live reload: Go/templ changes restart the server, CSS hot-swaps, JS reloads |
| `make gen`     | Generate code: messages, templ, sqlc, catalog → TS types + JSON Schema |
| `make check`   | gofmt, templ fmt, go vet, golangci-lint, tsc (TS 7), Biome, govulncheck |
| `make test`    | Tests with the race detector |
| `make e2e`     | Browser tests (`e2e/`, go-rod + local Chrome); `E2E_HEADFUL=1` to watch, `E2E_SHOTS=dir` for screenshots |
| `make new name=x` | Scaffold a module |
| `make eval`    | Score the configured model (`APP_LLM_*`) on the agent evals |
| `make budget`  | Build, boot and measure against the budgets below. Fails if any is over |
| `make cluster` | Three nodes (one JetStream cluster) behind a load balancer on :8080 |
| `make bench`   | Load test: SSE fan-out and actions/s, on one node, then three (`BENCH_FLAGS` to vary) |
| `make build`   | Static, CGO-free binary with embedded, precompressed assets → `bin/app` |
| `make ci`      | `check` + `test` + `budget` + `e2e` |
| `make fresh`   | Generate an app from this tree with gonew, then `make init` and `make ci` in it (`FRESH_FLAGS=-drop-example`) |

## Budgets (enforced)

| Budget | Limit | M8 actual |
|--------|-------|-----------|
| JS, first route (gzip) | 30 KB | 26.0 KB (htmx 4 + SSE ext + platform client + UI kit + passkeys + offline + i18n) |
| CSS, first route (gzip) | 10 KB | 4.7 KB |
| HTML, first route (gzip) | 14 KB | 2.1 KB |
| Binary | 30 MB | 26.8 MB (embedded NATS JetStream + pure-Go SQLite + WebAuthn) |
| Cold start → ready | 50 ms | ~21–28 ms, median of three boots (incl. JetStream boot, KV buckets, migrations, catch-up) |
| HTML p99 (local) | 10 ms | 0.3–0.4 ms |

The assistant adds no JavaScript: its UI is server-rendered and streamed.

The service worker (`sw.js`, 1.6 KB gzip) loads after the page and isn't counted.

## Layout

```
cmd/app            the binary (runs internal/app.Modules)
cmd/dev            development loop
cmd/webbuild       esbuild (Go API) → web/dist
cmd/budget         budget enforcement
cmd/new            module scaffolder (make new; templates in internal/tools/scaffold)
cmd/rename         rename the module path everywhere (make init runs it after gonew)
cmd/fresh          make fresh: gonew → make init → make ci, from this tree
cmd/cluster        make cluster: n nodes + a load balancer (internal/tools/cluster)
cmd/loadgen        make bench: SSE fan-out and action throughput
e2e/               browser tests: e2e.Start, Member/SignIn/Join/Visitor pages, Offline/Online
                   (a per-profile network cut), console-error checks
internal/platform  kernel, config, httpx, assets, devreload
                   catalog, action, eventlog, bus, db, projection, reactor, stream, codegen,
                   id, identity, limit, mail, presence, rank, hlc
                   jobs, worker, tracing, blob (+ s3), i18n
                   llm (provider interface, endpoints, router; openai, anthropic, fake, connect)
                   kerneltest (end-to-end harness for module tests)
internal/modules   batteries: telemetry, auth, email, ratelimit, tenancy, uploads, agent
                   (one folder each, removable)
internal/ui        page shell and shared templ components
internal/app       app.go (the module list) and feature modules (one folder each)
web/               styles (layered vanilla CSS), components (TS custom elements: toasts, palette,
                   sortable list, …), lib (client runtime: actions, forms, dialogs, hotkeys,
                   stream, offline + outbox), sw (service worker), gen (generated types),
                   third_party (vendored htmx)
tools/tools.mod    lint, vuln, sqlc and gonew, pinned apart from the app's go.mod
docs/              architecture, guides, decisions, backlog
```

## Configuration

All configuration comes from the environment (see `.env.example`): `APP_ENV`, `APP_ADDR`,
`APP_PUBLIC_URL`, `APP_DATA_DIR`, `APP_LOG_LEVEL`, `APP_SHUTDOWN_TIMEOUT`, `APP_NODE`;
`APP_NATS_CLUSTER`, `APP_NATS_ROUTES`, `APP_NATS_CLUSTER_SECRET`, `APP_NATS_CLUSTER_NAME`,
`APP_NATS_REPLICAS` (cluster the embedded NATS servers), or `APP_NATS_URL` (join an
external NATS cluster instead of embedding one).

Batteries: `APP_NAME`, `APP_SESSION_TTL` (auth); `APP_SMTP_URL`, `APP_MAIL_FROM` (email;
without SMTP, dev and test capture mail at `/_dev/mail`); `APP_RATELIMIT`,
`APP_RATELIMIT_POST`, `APP_CLIENT_IP_HEADER` (ratelimit); `APP_LLM_*` (models, see
Agents), `APP_AGENT_NAME`, `APP_AGENT_INSTRUCTIONS`, `APP_AGENT_MAX_STEPS`,
`APP_AGENT_TIMEOUT` (agent); `APP_BLOB_URL` (`nats`, `file:///path` or
`s3://bucket/prefix?endpoint=…&region=…`), `APP_BLOB_KEY_ID`, `APP_BLOB_SECRET`,
`APP_UPLOAD_MAX` (uploads); `OTEL_EXPORTER_OTLP_*`, `OTEL_SERVICE_NAME` and the other
standard `OTEL_*` settings, `http/json` only (telemetry). Passkeys need a domain
(`localhost` works); on a bare IP only magic links are offered.

[Deploying](docs/guides/deploying.md) covers production: TLS, health checks, backups and
clusters.

## License

MIT
