# bootstrap-template — Plan

A hyper-minimal, performant, scalable web stack template. Go on the server, hypermedia (htmx 4) on the client,
vanilla web components where interaction quality demands it, and **every message in the system is a
well-known, versioned Go struct**.

**The template is the product.** It ships *mechanisms* (typed catalog, event log, projections, streaming,
offline sync, identity, tenancy, agent runtime, batteries), not product features. The only domain code it
contains is one small, deletable `example` module. That module is living documentation, and it's also the
fixture the framework's own end-to-end tests run against.

Apps are *generated* from the template (`gonew`, which rewrites the module path) and own their copy. The first
one, an agentic multi-user task manager, is a **separate project** that also proves out the template.

---

## 1. Principles

1. **One way to change state.** Every mutation is an `Action` struct, whether it comes from an htmx form, a web
   component, the offline outbox, or the AI agent. Handlers turn actions into `Event`s, and events are the only
   things that change data.
2. **The platform first.** HTML over the wire, SSE, `<dialog>`, `popover`, View Transitions, Speculation Rules,
   cascade layers, container queries. JS is for interactions that actually need it.
3. **Light at rest, strong under load.** A single static binary with embedded NATS and SQLite. The same binary
   clusters horizontally without code changes.
4. **Generated, never duplicated.** TS types, JSON Schemas (agent tools), subject names and i18n keys are
   generated from Go. Hand-written copies are a bug.
5. **Every module can be removed.** Each battery is one package plus one line in `main.go`.
6. **Budgets are enforced, not hoped for.** Payload, binary size, cold start and latency are checked in `make check`.
7. **Generic first.** If a feature only makes sense for one kind of app, it belongs in that app, not here. The
   template answers "how", never "what".

---

## 2. Stack (decided)

| Concern            | Choice                                                                 |
|--------------------|------------------------------------------------------------------------|
| Language           | Go (language 1.26, toolchain pinned to 1.27.x; stdlib `net/http` routing, `slog`, iterators, `testing/synctest`) |
| HTML               | templ (type-checked components compiled to Go)                         |
| Hypermedia         | htmx 4 (fetch-based, built-in morphing, `hx-sse:connect`, `<hx-partial>`) |
| Rich interactions  | Vanilla Custom Elements in TypeScript, bundled by esbuild (Go API)     |
| Transport          | SSE for server→client (one stream per tab); `POST /a/{action}` for client→server |
| Event backbone     | Embedded NATS + JetStream (in-process; nodes' servers cluster over routes, or join an external cluster) |
| Storage            | SQLite (WAL, pure-Go driver `modernc.org/sqlite`) + sqlc for typed queries |
| Client storage     | IndexedDB (tiny wrapper): the outbox. The page's markup is the snapshot |
| Offline            | Hand-written Service Worker (~150 LoC): precache, saved pages, Background Sync |
| CSS                | Vanilla: `@layer`, nesting, `@container`, `:has()`, OKLCH tokens. No build. |
| IDs / clocks       | UUIDv7 for IDs; Hybrid Logical Clocks for conflict ordering            |
| Auth               | Passkeys (go-webauthn) + magic-link fallback; `__Host-` session cookies |
| CSRF               | Go `http.CrossOriginProtection` (Fetch Metadata) + SameSite            |
| LLM                | Provider-neutral interface; raw `net/http` adapters for OpenAI Chat Completions (OpenAI, Ollama, LM Studio, llama.cpp, vLLM, OpenRouter, Gemini, Groq, …) and Anthropic Messages, endpoint presets from env, `connect.Register` for other APIs, `fake` |
| Agents in          | MCP server (Streamable HTTP, stateless JSON) at `/mcp`, per-user hashed keys |
| Observability      | OpenTelemetry (traces + metrics), slog bridge, trace context carried in envelopes |
| Tooling            | Plain `Makefile`; Go `tool` directives pin all Go tools (`go tool templ`, `go tool sqlc`, …) |
| E2E                | go-rod (Go-native browser automation; offline tests cut a profile's own proxy link) |

**Node is never needed to build or run the app.** It is used only by `make check`, for TypeScript 7 (`tsc`,
the native compiler) type-checking and Biome for TS lint/format.

---

## 3. Architecture

```
            ┌───────────── browser tab ─────────────┐
            │ htmx 4 ── forms/links ──┐              │
            │ <web-components> ──┐    │              │
            │  overlay (pending) │    │              │
            │  outbox ◄── SW ────┤    │              │
            └────────▲───────────┼────┼──────────────┘
      SSE (one per tab)          │    │ POST /a/{name}  (form or JSON, Idempotency-Key)
      unnamed: HTML partials     │    ▼
      named:   typed JSON events │  ┌──────────── Go binary (node) ─────────────┐
                                 │  │ ingress → decode → Validate() → authorize │
                                 │  │      → Handler(state, action) → []Event   │
                                 │  │      → JetStream append (optimistic conc.) │
                                 │  │                                            │
                                 └──┤ stream hub ◄── NATS subscription ◄────────┤
                                    │      └─ renderers: Event → templ partials  │
                                    │ projector: Event → SQLite read models     │
                                    │ agent: NL → tool calls (= Actions)        │
                                    └───────────────────────────────────────────┘
                     N nodes ⇄ NATS cluster (JetStream R3) — same binary, flag-flipped
```

### 3.1 Source of truth (decided)

**The JetStream log is the source of truth. SQLite holds per-node projections (read models).**

- Writes: action → handler → events appended to JetStream with *expected last sequence per aggregate subject*
  (optimistic concurrency, no locks).
- Every node runs projectors that consume the log into its local SQLite, so reads are fast, local and plain SQL.
- **Read-your-writes:** the ingress waits until the local projector reaches the appended sequence before
  responding. The sequence acts as a consistency token.
- **Scaling:** add nodes. Each node gets its own SQLite and they all share the NATS cluster. No SQLite
  replication tooling is needed.
- Node-local state that must still be shared (sessions, rate limits, presence, locks) goes in **NATS KV**.
- **Rebuild:** delete a node's SQLite and it replays the log. Snapshots come later, if they're ever needed.

Single-node mode is the same code: embedded NATS with a file store in `./data`, one SQLite file. That's still
"one binary, one directory".

### 3.2 The catalog (strongly-typed everything)

```go
// internal/app/example/catalog.go
type CreateNote struct {
    NoteID id.ID  `json:"note_id" doc:"Client-generated UUIDv7"`
    Title  string `json:"title"   doc:"Short title, at most 200 characters"`
}
func (a CreateNote) Validate() error { ... }   // explicit; no reflection-magic validator

type NoteCreated struct {
    NoteID id.ID  `json:"note_id"`
    Title  string `json:"title"`
}

func Register(k *kernel.Kernel) error {
    catalog.DefineAction(k.Catalog, "notes.create.v1", createNote, catalog.Doc("Create a note"))
    catalog.DefineEvent[NoteCreated](k.Catalog, "notes.created.v1")
    projection.On(k.Projector, applyNoteCreated)
    stream.On(k.Stream, "notes", renderNoteCreated)
    ...
}

func createNote(ctx context.Context, c *catalog.Cmd, a CreateNote) error {
    c.ExpectNew(a.NoteID)                        // optimistic concurrency: aggregate must not exist
    c.Emit(a.NoteID, NoteCreated{a.NoteID, a.Title})
    return nil
}
```

- **Names are versioned** (`domain.verb.vN`). Actions are imperative (`notes.create.v1`) and events are past
  tense (`notes.created.v1`).
- **Handlers** take `(ctx, *Cmd, Action)`. They read state from projections (each row carries `version`, the
  aggregate's last log sequence), declare expectations (`Expect(agg, version)` / `ExpectNew(agg)`) and `Emit`
  events. A handler is a plain function, so testing it means building a `Cmd` and asserting on what it emitted.
- **Commit:** a single event is one JetStream publish. Several events go in one **atomic batch** (NATS ≥ 2.12),
  so all of them land or none do. The concurrency check rides on the first event of each aggregate using
  `Nats-Expected-Last-Subject-Sequence` with a wildcard `…-Subject` (NATS ≥ 2.11). Conflicts are retried by
  re-running the handler after the local projection catches up.
- **Subjects:** `evt.<tenant>.<aggregate-id>.<event-name>`. One stream, `EVENTS`, holds `evt.>`. Each event has
  `Nats-Msg-Id = <action-id>:<n>`, so retried actions are deduplicated by the server.
- **Envelope** (`catalog.Envelope`): `Seq, ID, Name, Tenant, Aggregate, Actor, Action (causation), Correlation,
  Time, Data`. It's stored as NATS headers plus a JSON body.
- **One tag set.** `json` tags drive JSON, form decoding (htmx posts forms) and schema generation. `doc` tags feed
  schema descriptions. Named string types that implement `Values() []string` become enums.
- **Codegen.** `bin/app gen` makes the app binary describe its own catalog, so `cmd/app` stays the only
  composition root. `make gen` runs it and writes:
  - `web/gen/catalog.ts`: TS types for every action and event, a discriminated union of wire events, and typed
    `send(name, payload)` / `on(name, handler)` helpers.
  - `web/gen/schema.json`: JSON Schema for every action. These become the agent's tool definitions (M5).

### 3.3 Projections, streaming and the wire protocol

- **Projector** (one per node). An ordered JetStream consumer on `evt.>` starts from the checkpoint stored in
  SQLite. It applies events to read models in batched transactions and advances the checkpoint *in the same
  transaction*, so each event takes effect exactly once. `WaitFor(seq)` gives read-your-writes.
- **Stream hub.** After each commit, the projector hands events to an in-process hub. Every SSE connection on
  the node is fed from that hub, so there's no per-connection JetStream consumer and fan-out is in-memory. A ring
  buffer of recent events serves reconnects. A client behind the ring is replayed from the log. Only one more than
  10k events behind (or ahead of a node that never catches up) gets `event: stream.reset` and reloads.
- **Client → server:** `POST /a/{name}`.
  - Body: a form (htmx or plain HTML) or JSON (components, outbox). The same struct decodes from both.
  - `Idempotency-Key` header: the action ID. The client lib sets it per htmx request. Plain forms carry a
    server-rendered `_key` field, so a double submit is harmless.
  - Response by caller:
    - **plain form, no JS:** `303` back to the page (progressive enhancement).
    - **htmx:** `200` with an empty body. That clears the `#flash` error outlet, and the stream delivers the
      change to *every* tab, including this one.
    - **JSON:** `{"action_id","seq","duplicate"}`.
  - Every response waits (≤ 2 s) until this node's projections include the write (read-your-writes).
  - Errors are typed: validation `422` with field errors, `403`, `404`, conflict `409`. htmx gets an error
    fragment and JSON gets `{"error":{…}}`.
- **Server → client:** `GET /stream?ch=<channel>…&after=<seq>`, opened with `hx-sse:connect`, one per tab.
  - A page renders at projection sequence *S* and connects with `after=S`, so nothing falls between render and
    connect. After that, `Last-Event-ID` takes over.
  - **Channels** are registered by modules. A channel renders events into HTML partials (`<hx-partial>` /
    `hx-swap-oob`), which htmx morphs into the page. With `json=1`, events are also sent as named messages
    (`event: notes.created.v1`) carrying the typed envelope, for web components.
  - `id:` is the log sequence. There are heartbeats and `retry:` hints, and the stream ends cleanly on
    `Kernel.Draining()`.
- Long-running request streams (agent replies) use htmx's SSE-on-POST: tokens are appended with `beforeend`, and
  `hx:release` frees the UI early.

### 3.4 Offline and sync

| Layer   | Behaviour |
|---------|-----------|
| SW      | Precache the hashed assets and `/offline` (the list is prefixed onto `/sw.js` by the server, so a deploy is a new worker). Navigations are network first, with navigation preload, saving each good HTML response; offline, or after 4 s, the saved copy, else `/offline`. Background Sync where supported; otherwise replay on `online`, `visibilitychange` and the next page. |
| Snapshot | The page itself: server-rendered markup, saved by the SW and refreshed as the stream changes it. There's no client-side copy of the data to keep in sync. |
| Outbox  | IndexedDB, written by the page and the SW (the page may navigate away before its own write commits). Sent oldest first under a Web Lock, one sender across tabs and the worker, each with its idempotency key, `Action-Age` and `Action-Scope`. 401/412/429/5xx and network errors wait; other 4xx are refused: undone, with a toast or field errors. |
| Writes  | `catalog.Offline` actions apply to the markup at once (htmx forms are intercepted; `post()` queues), as an overlay over the server's state, dimmed until confirmed. |
| Conflicts | **Per-field last-writer-wins by HLC.** The server turns `Action-Age` into an HLC time (when the change was made, by the client's own clock, so skew between devices doesn't matter); handlers skip changes older than the field's clock. Deletes win. Order uses **fractional indexing**, so concurrent reorders never collide. |
| Reconcile | Before a stream swap touches a collection, the overlay comes off; after it, pending changes are re-applied on top (rebase). A confirmed change drops out once the stream has passed its sequence. Back online, the outbox waits for the stream to reconnect, so its catch-up lands first. |
| Scope   | Generic and opt-in. A module marks actions `catalog.Offline(Insert/Update/Delete/Move(collection, id…))` and marks up the collection (`data-collection`, `data-id`, `data-<field>`, `data-bind`, `ui.Prototype`). Everything else is read-only from saved pages when offline. |

HLC and rank logic live on the server only: clients send an age and a neighbour, never a clock or a rank.

### 3.5 The agent runtime (generic)

- **Models are configuration.** `llm.Provider` is `Stream(ctx, Request) iter.Seq2[Chunk, error]` (text deltas,
  tool calls, usage, stop reason). Adapters use raw `net/http`, no SDKs: `openai` (Chat Completions, which nearly
  every local server and gateway speaks), `anthropic` (Messages) and `fake` (scripted, plus a dev stand-in).
  `llm.FromEnv` reads endpoints (`APP_LLM_URL` = a preset or URL, `_MODEL`, `_KEY`, `_API`, `_HEADERS`; more
  named in `APP_LLM_ENDPOINTS`), and `kernel.New` connects them to `k.Models` (an `llm.Router`) through
  `llm/connect`, failing at boot on a mistake. `connect.Register(api, adapter)` adds another API.
- **The tools are the catalog.** Actions and queries opt in with `catalog.Agent(Direct|Confirm)`; the default is
  never. Schemas come from `codegen.SchemaOf`, descriptions from `catalog.Doc` and `doc:` tags. A tool runs
  through the dispatcher as the person (`Principal.Agent` set, role re-resolved via `k.Roles` each step), so the
  agent can never do more than they could, and every event it causes carries `Envelope.Agent`.
- **Queries** (`catalog.DefineQuery[Q, R]`) are typed reads for agents. A query whose result is a
  `templ.Component` is a **view**: the assistant shows it in the conversation, rendered for the reader with
  current data whenever the conversation renders. Which views exist is up to the app.
- **Autonomy:** `direct` runs; `confirm` becomes a proposal the person approves or declines (asking something
  else declines what's waiting); anything else is invisible.
- **Runs are event-sourced conversations.** A thread's events are its transcript (asked, replied with calls,
  tool ran, proposed, decided, run ended). A reactor on each takes the next step once it commits, and records the
  outcome against the thread version it read (`agent.record.v1`), so a stale or duplicate step records nothing.
  Runs survive restarts, run once per cluster, are stoppable (cancelling the in-flight step on whichever node
  has it) and retryable. Token deltas are `Hub.Push` partials (core NATS, not stored) on a private channel.
- **Bring your own agent:** `/mcp` serves the same tools to any MCP client, authenticated by a per-user key
  (read or read-write, hashed, revocable). `confirm` tools become proposals in the key's own thread.
- **Evals:** `make eval` runs `agenteval` cases (beside each module, `eval_test.go`, build tag `eval`) against
  the configured model and reports steps, tokens and time. Deterministic tests use `fake.Script`.
- **Routines** are scheduled agents: instructions and a cron schedule (with a time zone), private to the person
  who set them. Each firing is a job that starts an ordinary conversation of kind `routine`, as its owner with
  their role at that moment. A routine runs with nobody watching, so it *proposes every change*, whatever the
  tool's autonomy, and reads freely; the person decides in the run's conversation. "Run now" starts the same
  run by hand. The schedule is a JetStream message schedule kept in step by a reactor.

### 3.6 Identity and tenancy (generic)

- Users, tenants, memberships, roles (`owner`, `admin`, `member`, `viewer`; apps can extend them), and email
  invites.
- Policies are declared on each action, so authorization is visible beside the action it guards.
- Every subject and query is tenant-scoped. A stream only receives its session's tenant. Membership changes
  reconfigure live streams.
- Presence (who is here) uses NATS KV with a TTL.
- Two kernel ports keep this removable: `Identify` (who: the auth battery) and `Scope` (which tenant and role:
  the tenancy battery). Without auth everyone is one anonymous owner; without tenancy all users share the
  default tenant.

---

## 4. Batteries (all included, each removable)

```go
// internal/app/app.go (cmd/app runs kernel.Main(app.Modules()...))
func Modules() []kernel.Module {
    return []kernel.Module{
        telemetry.Module(), email.Module(), ratelimit.Module(), auth.Module(), tenancy.Module(),
        uploads.Module(), agent.Module(),
        home.Module(), example.Module(),
    }
}
```

A module is `kernel.ModuleFunc{ID, Fn}`. Batteries fill kernel *ports* (`Identify`, `Scope`, `Roles`, `Users`,
`Mailer`, `Limiter`, `Files`, `SignInPath`, `NoTenantPath`; `Models` is filled from config) and add header items, routes, catalog entries, reactors and jobs.
Jobs and i18n turned out to be mechanisms every module uses, so they live in the platform (`k.Jobs`,
`internal/platform/i18n`) rather than as batteries. An app with only `en.json` files pays nothing for i18n.

| Module     | Contents |
|------------|----------|
| auth       | Passkeys (register/login), magic-link fallback, sessions in NATS KV, `__Host-` cookies, CrossOriginProtection |
| email      | `Mailer` interface; SMTP adapter; **dev mailbox** (captured mail viewable at `/_dev/mail`); templ emails |
| jobs (platform) | Typed `jobs.Define[T]`, a JetStream work queue, retries with backoff, dead letters, delays and cron via JetStream message schedules |
| uploads    | A file is an action field (`blob.File`, `accept`/`max` tags); multipart streamed into a content-addressed, per-tenant store (NATS object store by default, a directory, or S3) |
| i18n (platform) | `messages/<locale>.json` per package, turned into typed keys (Go and TS); cookie, then Accept-Language; plurals via x/text; streams rendered per locale |
| ratelimit  | Token bucket per IP/user/action; local by default, NATS-KV-backed in cluster mode |
| telemetry  | OTel traces and metrics; OTLP/HTTP (JSON) export when configured; one trace spans **click → action → event → SSE**; a waterfall at `/_dev/traces` |
| tenancy    | §3.6 |
| agent      | §3.5 |

---

## 5. Repository layout

```
bootstrap-template/
├── Makefile
├── go.mod                       # includes `tool` directives (templ, sqlc, golangci-lint, govulncheck)
├── cmd/
│   ├── app/                     # main.go: runs internal/app.Modules()
│   ├── dev/                     # development loop (watch, rebuild, restart)
│   ├── webbuild/                # esbuild Go API → web/dist
│   ├── budget/                  # budget enforcement against a real binary
│   ├── new/                     # module scaffolder (templates in internal/tools/scaffold)
│   ├── cluster/                 # make cluster: n nodes + a load balancer (internal/tools/cluster)
│   └── loadgen/                 # make bench: SSE fan-out + action throughput generator
├── internal/
│   ├── platform/                # the kernel: small, stable, boring
│   │   ├── kernel/ httpx/ assets/ config/ devreload/
│   │   ├── catalog/ bus/ db/ projection/ stream/ action/ id/ codegen/ hlc/ rank/
│   │   ├── llm/ (openai/ anthropic/ fake/ connect/) jobs/ worker/ tracing/ blob/ (s3/) i18n/
│   ├── modules/                 # batteries: auth email uploads ratelimit telemetry tenancy agent
│   ├── app/                     # app.go (the module list: the composition root) + feature modules
│   │   ├── home/
│   │   └── example/             # deletable reference module: catalog.go handle.go project.go stream.go
│   │                            #   migrations/*.sql views.templ *_test.go
├── web/
│   ├── styles/                  # tokens.css base.css layout.css components.css (layers, no build)
│   ├── components/              # generic UI primitives: <toast-stack> <command-palette> <sortable-list> … (TS)
│   ├── lib/                     # element.ts stream.ts actions.ts forms.ts offline.ts outbox.ts …
│   ├── sw/sw.ts                 # the service worker (shares outbox.ts)
│   ├── gen/                     # generated TS (committed)
│   └── vendor/htmx.min.js       # vendored + hash-pinned
├── e2e/                         # go-rod: multi-tab sync, offline, cross-node, passkeys (virtual authenticator)
└── docs/                        # ARCHITECTURE.md, ADDING-A-FEATURE.md, decisions/ (ADRs)
```

Assets come from `embed.FS` with content-hashed URLs computed at startup, served
`Cache-Control: immutable` with precompressed brotli/gzip. The templ helper is `asset("styles/base.css")`.

---

## 6. Makefile (the whole developer workflow)

| Target          | Does |
|-----------------|------|
| `make dev`      | `templ generate --watch` with proxy reload, in-process esbuild watch, auto-restart; dev mailbox and dev LLM (`fake`) by default |
| `make gen`      | messages (`msggen` → typed Go and TS keys), templ, sqlc, catalog codegen (`bin/app gen` → TS types, JSON Schema) |
| `make new`      | scaffold a module: `make new name=billing [item=invoice]`, then gen + its tests |
| `make check`    | gofmt/templ fmt check, golangci-lint, `tsc --noEmit` (TS 7), Biome, govulncheck, **budgets** |
| `make test`     | `go test -race ./...` |
| `make e2e`      | go-rod suite, including offline, multi-tab and cross-node scenarios |
| `make cluster`  | 3 nodes (embedded NATS servers routed into one JetStream cluster, R3) behind a small Go load balancer on :8080 |
| `make bench`    | `cmd/loadgen`: one node, then a 3-node cluster; SSE fan-out (streams, memory, delivery latency) and actions/s |
| `make eval`     | agent transcript replay |
| `make build`    | static, trimmed, CGO-free binary for host or `GOOS/GOARCH` |
| `make clean`    | — |

## 7. Budgets (enforced by `make check`)

| Budget | Target |
|--------|--------|
| JS on first route (gz) | ≤ 30 KB |
| CSS (gz) | ≤ 10 KB |
| Binary | ≤ 30 MB |
| Cold start to first request served | ≤ 50 ms (single node) |
| HTML action p99 (local) | ≤ 10 ms |
| Lighthouse (mobile, slow 4G) | 100 performance / 100 a11y |

Security baseline: strict CSP with no `unsafe-inline`/`unsafe-eval` (so no `hx-on`; behaviour lives in
components and listeners), Trusted Types where supported, HSTS, COOP/CORP, and Permissions-Policy.

---

## 8. Milestones

Each milestone ends with something you can demo and with `make check test e2e` green.

| # | Milestone | Demo |
|---|-----------|------|
| M0 ✅ | **Skeleton:** Makefile, tool pins, kernel, config, slog, assets pipeline, dev reload, CSS tokens and layout, budgets in CI | Styled hello page, live reload, budget report |
| M1 ✅ | **Core:** ids, catalog + codegen, embedded JetStream, SQLite + per-module migrations, projector (checkpointed, `WaitFor`), action ingress (form/JSON, idempotency, atomic multi-event commit, OCC retry, typed errors, no-JS fallback), stream hub (channels, ring replay, reset), TS event runtime, `example` module | Two tabs: an edit in one morphs into the other; drop the network and it resumes from `Last-Event-ID`; works with JS disabled |
| M2 ✅ | **Identity and tenancy:** passkeys, magic link, sessions (KV), email + dev mailbox, tenants, roles, invites, action policies, tenant-scoped streams, rate limits | Two users in one tenant, each seeing the other's edits; a third tenant sees nothing |
| M3 ✅ | **Client runtime, UI kit and DX:** generic components (toasts, dialog, command palette, sortable list, form behaviours), `make new` scaffolder, go-rod e2e harness | `make new name=x` gives a working, tested, streaming module in seconds |
| M4 ✅ | **Offline sync engine:** SW, IndexedDB store, outbox, HLC, per-field LWW, fractional rank, rebase, synced-collection API | The example module works offline and converges with concurrent edits |
| M5 ✅ | **Agent runtime:** llm interface, OpenAI-compatible and Anthropic adapters, BYO endpoints, catalog→tools, queries and views, autonomy policies, proposals, durable runs, token streaming, MCP for connected agents, eval harness | Ask in natural language and the example module's actions run, streamed live |
| M6 ✅ | **Remaining batteries:** jobs and cron, uploads, i18n, end-to-end OTel traces, scheduled (proposal-only) agents | A trace waterfall from click to SSE |
| M7 ✅ | **Scale proof:** `make cluster`, cross-node e2e, `make bench` numbers recorded in docs | A tab on node A sees writes from node B; published fan-out numbers |
| M8 | **Docs and generation:** README, ARCHITECTURE, guides, ADRs, `gonew` flow | `gonew` produces a fresh app that passes `make ci` |

**After the template:** the agentic task manager is built as its own repository, generated from the template.
Anything it needs that turns out to be generic is pushed back upstream.

---

## 9. Decisions log

| # | Decision |
|---|----------|
| D1 | JetStream log is the source of truth; SQLite is a per-node projection (§3.1). |
| D2 | First-route JS budget: ≤ 30 KB gz. |
| D3 | Agent runs on request (with confirmation for destructive actions) **and** as scheduled, proposal-only suggestions. |
| D4 | LLM: provider-neutral, raw-HTTP adapters (OpenAI-compatible and Anthropic), endpoints from configuration with no default provider; `fake` for tests and dev (superseded in M5 by D28). |
| D5 | Node only for `make check` (TypeScript 7 `tsc` and Biome). Never needed to build or run. |
| D6 | MIT licence. GitHub Actions CI from M0. |
| D7 | Evergreen browsers; View Transitions, Speculation Rules and Background Sync are progressive enhancements. |
| D8 | The template is the product. Demo and product apps are separate repos generated with `gonew`. The template carries only a deletable `example` module. |
| D9 | Handlers read projections and use optimistic concurrency on per-aggregate log sequences. Multi-event actions commit as atomic JetStream batches. |
| D10 | SSE fan-out is fed by the local projector through an in-process hub with a replay ring. There are no per-connection JetStream consumers. |
| D11 | Rendered stream partials are per channel, not per viewer. Per-viewer differences (e.g. "you") are handled by CSS or by components reading the JSON envelope. |
| D12 | htmx View Transitions are opt-in per swap, never global. |
| D13 | Identity is two ports: `Identify` (who, from the auth battery) and `Scope` (tenant and role, from the tenancy battery). Authorization is per action (`Allow`, `Internal`, `RateLimit`) and checked by the dispatcher for every transport. |
| D14 | Users and credentials are event-sourced in the `system` tenant. Uniqueness (one user per email) uses a derived aggregate ID (`id.Derive`) with `ExpectNew`, so it holds across nodes without a unique index in the log. |
| D15 | All of a tenant's membership events are on the tenant's own aggregate. Membership changes are totally ordered, and invariants ("always an owner", "admins can't touch owners") hold under concurrency via OCC. |
| D16 | Invites carry no secret. They are accepted by signing in with the invited address, which the magic link has verified. Magic-link and passkey-ceremony tokens live hashed in KV, single use (revision-checked delete). |
| D17 | The current tenant is a cookie, checked against membership on every request. Switching resets the session's streams, so one browser session shows one tenant at a time. |
| D18 | Action responses carry only toasts (errors, `catalog.Success`); state changes arrive on the stream. Action forms target the toast stack, so a response still lands when the stream has removed its form first. |
| D19 | Order is a fractional rank string (`internal/platform/rank`, base-62, golden vectors in `testdata/` for any client port). Moves name a neighbour (`after`), and the server picks the rank between it and the next row. |
| D20 | Module scaffolding is plain `text/template` files in Go (`[[ ]]` delimiters, so templ and Go braces are untouched), and app wiring is a marker line in `internal/app/app.go`. |
| D21 | Offline state is an overlay on server-rendered markup, not a client-side store. The page is the snapshot (saved by the service worker), pending changes are re-applied over each stream swap, and declarative markup (`data-<field>`, `data-bind`, `ui.Prototype`) says how a change shows. |
| D22 | Clocks are assigned by the server. A queued change carries its age (`Action-Age`, measured on the client's own clock), which the server turns into an HLC time stored with the event (`Ev-Clock`). Clients never compute a clock or a rank, so there's no TS port of either. |
| D23 | Queued changes carry the session they were made in (`Action-Scope` = actor/tenant) and wait (412) rather than land in another account or workspace. Saved pages are dropped on sign-out or a workspace switch. |
| D24 | An action, once received, runs to completion even if the client goes away (`context.WithoutCancel`, `CommitTimeout`): a click followed at once by a navigation must not lose the change. |
| D25 | Agent runs are event-sourced conversations driven by reactors, not a separate job system: each step is recorded against the thread version it read, which makes runs durable, once-per-cluster, stoppable and auditable with no new machinery. |
| D26 | Agent-composable UI is views as queries: a `catalog.DefineQuery` returning a `templ.Component`, called like any tool and rendered live for the reader. It replaces the planned `views.compose.v1`: no second registry, and views get the catalog's typing, schemas and authorization. |
| D27 | Connected agents come in through MCP (Streamable HTTP, one JSON response per request, no session), with per-user keys (hashed, read or read-write). Their `confirm` calls are proposals in a per-key thread, decided in the same UI as the assistant's. |
| D28 | Models are configuration: `APP_LLM_*` endpoints with presets, several at once, connected in `kernel.New` and checked at boot. Another API is one `connect.Register` call. There's no default hosted provider; dev gets a stand-in. |
| D29 | An agent is always someone's: `Principal.Agent` names it, events record it (`Ev-Agent`), and its role is the person's, re-resolved through `k.Roles` at every step or request, so removal or demotion applies at once. |
| D30 | Jobs are JetStream: a work-queue stream shared by every node, whose own message schedules fire delayed and repeating jobs. No leader election, no polling. Schedules declared in code (`jobs.Repeat`) are reconciled at start; runtime ones (`Schedule`) are keyed per use. |
| D31 | Telemetry exports OTLP/HTTP with JSON, by our own small exporters: the official OTLP exporters (gRPC/protobuf) cost about 11 MB of binary. Trace context travels in events (`Ev-Trace`) and job headers, so one trace runs click → action → event → projection → SSE. Hot-path spans are skipped unless tracing is on. |
| D32 | Uploads are content-addressed per tenant (`tenant/sha256`), so isolation is by key. A file is an ordinary action field (`blob.File`) with limits in `accept`/`max` tags, checked at boot; multipart parts are stored only after the action is authorized, and a file named in JSON is re-checked against the store. |
| D33 | Messages live beside the code that shows them (`messages/<locale>.json`, `en` the source) and are generated into typed Go methods and TS keys; the generated init registers them, so deleting a package deletes its messages. Stream partials are rendered once per locale in use, lazily for a replay. Language names are a message, not `x/text/language/display` (2.5 MB). |
| D34 | Scheduled agents are routines: a job starts an ordinary conversation (kind `routine`) as the owner, and every change in it is proposed whatever the tool's autonomy. No second runtime; D3's "proposal-only suggestions" are proposals like any other. |
| D35 | A cluster is the same binary on every node: each node's embedded NATS server routes to the others (`APP_NATS_CLUSTER`, `APP_NATS_ROUTES`) into one JetStream cluster, R3 by default; an external NATS cluster stays an option (`APP_NATS_URL`). Nodes need no affinity: read-your-writes follows a short-lived `seen` cookie (the sequence of your last write), streams resume from their cursor on any node, and work that must happen once (reactors, jobs, mail) is a shared durable consumer. |
| D36 | Event streams aren't gzipped. A compressor per open stream costs about 600 KB resident and CPU for every message to every tab, which is what limits a node's tabs; messages are small and rendered once for all of them. HTML and JSON still are. |

## 10. Implementation notes

- **Navigation** uses native MPA navigations with cross-document View Transitions and Speculation Rules
  prefetch (sent as a `Speculation-Rules` header, which is CSP-clean). `hx-boost` is deliberately not used.
  Pages stay real documents, work offline from the SW cache, and the SSE stream resumes via `Last-Event-ID`.
- **CSP** is strict (`script-src 'self'; style-src 'self'`). htmx runs with `includeIndicatorCSS:false` and no
  `hx-on`/`js:` features. Spacing modifiers are data attributes (`data-gap="l"`), never inline styles.
- **Assets** are hashed when the server starts (no build manifest). `.br`/`.gz` siblings are negotiated.
  `web/dist/root/` is served at `/`.
- **Tools** are pinned with Go `tool` directives. Lint and vuln tools live in `tools/go.mod`, so the app's
  `go.mod` stays lean.
- **Shutdown**: `Kernel.Draining()` closes first, so long-lived streams end while in-flight requests finish.
- **Budget tool** primes the binary once before timing cold start. macOS scans new executables on their first
  launch (~180 ms), and that cost belongs to the OS, not the app.

### From M1

- **Catalog API:** `catalog.DefineAction(c, name, handler, catalog.Doc(…))` and `catalog.DefineEvent[E](c, name)`.
  `catalog.Event[E]` is the typed event that projections and renderers receive. Names are `domain.verb.vN`.
  Unknown JSON fields are rejected. Unknown form fields are rejected too, except `_`-prefixed transport fields
  (`_key`, `_next`).
- **Event log:** a stream `EVENTS` on `evt.<tenant>.<aggregate>.<event>` with `AllowAtomicPublish`, `DenyDelete`,
  `DenyPurge` and a 10-minute duplicate window. Multi-event actions go as one ADR-50 atomic batch (raw headers,
  since nats.go has no batch API yet). An aggregate's expectation must ride on its *first* message in a batch,
  because the server rejects checks on subjects already staged in the same batch. The check uses the wildcard
  `Nats-Expected-Last-Subject-Sequence-Subject: evt.<t>.<agg>.>`. A duplicate inside a batch is an *error*
  (10201), not a silent ack, so idempotency also relies on the projector's `_actions` table.
- **Projector:** an ordered consumer from checkpoint+1. It batches using `NumPending` (≤ 512 per transaction). The
  checkpoint, `_actions` and read models commit together. A failing handler blocks with backoff and never skips.
  `/readyz` waits for catch-up to the head seen at boot.
- **SQLite:** one writer connection (`_txlock=immediate`) and a `query_only` reader pool. Migrations are
  per module (`_migrations(module, version)`), not `PRAGMA user_version`, because modules are independent.
- **Stream hub:** renders once per event per channel, outside the projector goroutine. Frames are pre-encoded as
  SSE `data:` lines. A connection without a cursor starts at the *projector's* position, not the hub's, which
  can lag slightly (the race detector caught this). Id-only heartbeat messages advance `Last-Event-ID` past
  events the client didn't subscribe to.
- **htmx facts that shaped the design:**
  - htmx 4 core processes no `HX-*` response headers and swaps 4xx responses by default. So errors are
    fragments, and per-status behaviour uses `hx-status:NNN`.
  - SSE reconnects reuse the original URL plus `Last-Event-ID`, so `?after=` only matters on first connect.
  - `pauseOnBackground` closes background tabs' streams, and replay makes resuming exact. This is kept: it frees
    server connections.
- **View Transitions are opt-in per swap** (`transitions:false` globally). A running transition sends clicks to
  its overlay, and streamed updates from other users must never swallow a click.
- **Conflicts:** the dispatcher retries up to 10 times with jittered backoff, re-running the handler after the
  local projection reaches the log head. Eight concurrent writers on one aggregate converge.
- **Watchdogs:** Go binaries can catch `SIGALRM` (go-rod does). Browser probes need a `kill -9` watchdog, not
  only `perl alarm`.

### From M2

- **Policies:** `catalog.Allow(roles...)` (default: owner, admin, member), `catalog.Internal()` (only trusted
  server code, via `Dispatcher.Do` with a `System`-role principal; hidden as 404 over HTTP and left out of
  codegen) and `catalog.RateLimit(n, per)`. Order: authorize → rate limit → decode/validate. Pages run internal
  actions *on behalf of* a user: principal `{Actor: user, Role: System}`, so the event still records who.
- **Reactors** (`reactor.On[E](k.Reactors, name, fn)`) are durable JetStream consumers for side effects, once
  per cluster (invite emails). **`projection.AfterCommit`** hooks are node-local (stream resets on role change).
- **Sessions:** cookie `<user>.<secret>`; the KV key is `<user>.<sha256(secret)>`, so a bucket dump can't be
  replayed and a user's sessions list by prefix. Sliding expiry (refresh after an hour of use).
- **Magic links** open a confirmation page; only its POST uses the token. Mail scanners follow GETs.
- **Passkeys:** discoverable credentials, conditional UI (autofill) plus a button. Disabled on a bare-IP
  `APP_PUBLIC_URL` (WebAuthn needs a domain), so `kerneltest` uses `localhost`. Tested with
  `virtualwebauthn` in Go and Chrome's CDP virtual authenticator in the browser probe.
- **Stream resets** now also mean "your access changed": sign-out, session revocation, tenant switch, removal,
  role change. `stream.Reset(sel)` is cluster-wide (core NATS); `ResetLocal` is for AfterCommit hooks.
- **Presence:** each node heartbeats its open streams into KV bucket `presence` (key
  `<tenant>.<actor>.<node>`, TTL 60 s, beat 20 s, plus one on connect).
- **Per-role UI** follows D11: `<body data-role>` and CSS hide `data-write` controls from viewers. The server
  enforces roles regardless.
- **Leaving a streaming page** detaches the SSE element on `pagehide`, so the extension ends cleanly instead
  of logging a network error (address-bar navigations still cancel the fetch first; that one log is benign).
  A bfcache-restored page with an ended stream reloads.
- **Chromium view-transition race:** a page that is ready very early can be revealed before its styles are
  resolved, which skips the transition and throws "Transition was aborted… opt-in disabled". A tiny classic
  `reveal.js` after the stylesheet forces style resolution (CSP-clean, immutable-cached).

### From M3

- **Toasts and flash:** `ui.Toasts()` (in every page) is a `<toast-stack>` in the top layer (manual popover,
  re-raised above modal dialogs). htmx error and success responses are `<hx-partial hx-target="#toasts">`.
  After a no-JS post, `catalog.Success` becomes a 60-second `flash` cookie that the next document GET consumes
  (`httpx.WithFlash`, which skips prefetches).
- **Field errors** (422): `forms.ts` maps `li[data-field]` onto inputs (`setCustomValidity`, `aria-invalid`)
  and drops the toast if every error found its input.
- **Dialogs:** native `<dialog closedby="any">` with invoker commands, polyfilled where missing. `hx-confirm` and
  `ActionPost` confirmations use one `confirmDialog()`. `ui.Modal(asDialog, …)` renders a dialog for htmx
  requests and a full page otherwise, so a modal link is also a shareable URL.
- **Palette:** commands are server-rendered links filtered per principal (`Command.If`); page controls join with
  `data-command`; `k.AddSearch` providers answer `GET /_search` (≥ 2 runes, 1 s timeout, `no-store`). Option
  links navigate natively, so ⌘/Ctrl-click opens a tab.
- **Sortable list:** pointer drag uses layout positions (not animated ones) and moves the *neighbour*, never
  the dragged item, which would lose pointer capture and focus. Keyboard: Space, arrows, Space or Escape, with
  live announcements. Without JS the handles are hidden.
- **Moves rank against the list as shown** (rank, then ID), not neighbour lookups. Ranks that can't order the
  result (empty ones from notes made before ranks existed, ties from concurrent creates) are repaired in the
  same atomic commit, fitting into the gap before the next usable rank, so a repair stays local.
- **Event log reads** use `FetchNoWait`: a waiting fetch idled out its whole timeout whenever fewer than a
  batch of messages matched (history modal, hub replay beyond the ring).
- **Read-only:** for viewers, `[data-readonly]` controls (and ones streamed in later) are `inert`.
- **e2e:** `e2e/` (build tag `e2e`) promotes the M2 probe. One shared headless Chrome, an incognito profile per
  user, every page failing its test on a console error, a 60 s hard limit per page, and reduced motion by
  default (a running view transition swallows clicks; `Motion()` turns it back on). `Click`/`Type` use CDP
  input only, so they work with JavaScript disabled. Skipped without Chrome, except in CI.
- **`make new`** writes the module, wires it, runs `make gen` and its tests in about 6 s. A test in
  `internal/tools/scaffold` does the same in a copy of the repo, so the templates can't rot.

### From M4

- **Overlay mechanics** (`web/lib/offline.ts`): applying a change records each field's server value, so undo is
  exact. Inserts clone `<template data-prototype>`, swapping `ui.ProtoID` for the new ID (the action ID, which
  `CreateNote` defaults its note ID to). Deletes hide (`hidden`), moves record that the collection was
  reordered, and undo re-sorts by `data-order` then ID. A focused input is never overwritten.
- **Acks:** an accepted change stays shown (dimmed less) until the stream passes its `seq`; a no-op (`seq` 0,
  e.g. a change that lost LWW) drops at once; a 5 s fallback covers sequences this page's channels never see.
- **Navigation preload** keeps SW-handled navigations real document requests (`Sec-Fetch-Dest: document`).
  Without it the worker's refetch consumed the flash cookie without showing it. Flash pages are `no-store`,
  as is the magic-link confirm page, so neither is saved.
- **Stream recovery:** the SSE extension retries a dropped stream but not a first connect that failed (a page
  opened offline). `stream.ts` retries those with backoff, and on `online` cuts any pending backoff short.
- **Toasts** with the same kind and text replace each other, so a batch of refused changes shows one message.
- **e2e offline:** each browser profile reaches the app through its own small proxy (`Page.Offline/Online`),
  because Chrome's offline emulation doesn't cover requests a service worker passes through. `App.Join` adds
  a member over HTTP. Four tests cover: offline changes surviving a reload and syncing; per-field LWW in both
  directions; a refused change being undone; and queued changes outliving their tab.

### From M5

- **Steps read the log head.** The projector batches by what's pending, so one atomic commit can land in two
  projection transactions. A step waits for the projector to reach the event log's last sequence before
  reading the thread, or it could act on half a commit (seen as a duplicate model call under `-race`).
- **Stopping** commits `RunEnded{stopped}`. An `AfterCommit` hook on every node cancels that thread's in-flight
  step; the step then records nothing. Results of tools that did run before the stop are still recorded
  (`record` accepts results for calls not yet answered even from a stale step), and a stopped run stays stopped.
- **Every call gets a result** in what the model is sent (declined, not run), since providers require the
  pairing. History is trimmed from the oldest question, keeping whole turns (`Options.History` characters).
- **Tool names** on the wire swap `.` for `_` (`notes_create_v1`); tool results are JSON (`ok`, `changes` or
  `result`, or `error` with code, message and fields) capped at 16 KB. An action run by an agent is idempotent
  per thread and call (`id.Derive`), so a redelivered step doesn't repeat it.
- **Model failures:** rate limits, overloads and network errors are retried (3 attempts, backoff); others end the
  run as `failed` with a sentence for the person (bad key, unknown model, unreachable) and a Try again button.
  `Options.MaxSteps` (12) bounds model turns per question.
- **Streaming:** the runner pushes text every 50 ms into `#draft-<thread>`; the recorded reply replaces it.
  Pushes aren't stored, so a reconnecting tab just gets the full reply when it's recorded.
- **MCP** refuses requests with a foreign `Origin` (DNS rebinding), answers notifications with 202 and GET with
  405, and negotiates the protocol revision (2025-11-25 down to 2024-11-05). Checked with the official
  Inspector CLI (initialize, `tools/list`, `tools/call` with structured content).
- **Evals measured locally** with llama.cpp's `llama-server` and the OpenAI adapter: Qwen3 4B (Q4_K_M) passes the
  three example cases (2–3 steps, 10–24 s each on a laptop); Qwen3 0.6B adds notes but doesn't look up IDs.

### From M6

- **Workers.** Reactors and jobs share `internal/platform/worker`: a heartbeat (`InProgress` every 20 s against a
  1 m ack wait), a per-run timeout, panic recovery and the backoff ladder (1 s, 5 s, 30 s, 2 m, 10 m, 30 m, then hourly).
- **Jobs.** `Enqueue` with `In`/`At` publishes a one-shot schedule; `Key` derives the job ID (`id.Derive`): enqueued now, a
  repeat within two minutes is dropped (JetStream's duplicate window); delayed, a later one replaces it. A job that runs out of retries is copied to
  `JOBS_DEAD` with its error; `Dead` lists them and `Retry` re-enqueues one. Jobs wait for this node's projections
  to reach the log head before running (`Queue.Ready`), so they read current state. `jobs/cron.go` is
  nats-server's own cron parser, so `Spec.Next` agrees with when the server fires.
- **Tracing.** `httpx.WithTracing` starts the request span (W3C `traceparent` in); the dispatcher adds action,
  handle, append and query spans; events carry the trace; the projector, reactors and stream hub continue it;
  each SSE frame is an `sse send` span. Jobs from a schedule are linked to the trace that set it, not parented.
  Logs carry `trace_id`/`span_id`. `OTEL_EXPORTER_OTLP_*` settings are read; only `http/json` is accepted.
- **Uploads.** `blob.Files.Save` spools to a temp file while hashing, sniffs the type from the first 512 bytes
  (the client's claim is ignored), and skips the write if the key exists. Files are served at
  `/files/{hash}/{name}` to the tenant's members only (404 otherwise), immutable and private, with `nosniff` and
  a `sandbox` CSP; Range works with the directory store. S3 is a hand-written SigV4 client (no SDK), path-style
  with an endpoint, virtual-hosted on AWS. Offline doesn't queue multipart forms.
- **i18n.** `cmd/msggen` checks every locale against `en.json` (keys, placeholders, plural forms) and fails the
  build on a mistake; a missing translation falls back to English and is reported. `Msg` is a templ component
  (escaped text) and `i18n.T` gives a string for attributes. The browser's strings come from `web/messages`,
  sent per page as a JSON script (`#messages`, CSP-safe) and read by `web/lib/i18n.ts`, plurals via
  `Intl.PluralRules`. The locale is the `lang` cookie (`POST /locale`, the footer picker) or Accept-Language;
  `<html lang dir>` follows it. `catalog.Success` takes a message key or text. Batteries' own pages (auth,
  tenancy, agent, telemetry) are English, apart from the header; they move to `messages/` the same way.
- **Routines.** The job's run is idempotent per firing (derived request and thread IDs). A routine whose owner
  left the workspace is skipped; one with no model connected waits for the next firing (`jobs.Permanent`).
  Cron only (no `@every`, no seconds), so a routine can't loop tightly. Time zones need the server's tz database;
  `import _ "time/tzdata"` embeds one (about 450 KB).


### From M7

- **Clustering.** `APP_NATS_CLUSTER` (this node's route address) and `APP_NATS_ROUTES` (every node's) make the
  embedded server a cluster member; `APP_NATS_CLUSTER_SECRET` guards the routes, `APP_NATS_CLUSTER_NAME` names
  the cluster and `APP_NATS_REPLICAS` sets copies per stream (default min(3, nodes)). NATS only routes once
  its client listener is up, so a clustered server listens on a random loopback port behind a random token;
  the process itself still connects in-process. `bus` gives every stream, KV bucket and object store the
  replica count, retries consumer creation while leaders are being elected, and waits at startup for a meta
  leader and enough peers. Consumers pull with a 10 s expiry and 1 s heartbeats, so a dead node's work moves
  within seconds: `TestCluster` measures write, read and reactor after a node loss at well under 2 s.
- **Read-your-writes across nodes.** After a write, a clustered node sets a `seen` cookie (the commit's
  sequence; 60 s, HttpOnly). Whichever node serves the next page waits (up to 2 s, then logs "projection
  lagging") for its projector to get that far. Streams don't need it: they resume from their cursor, and one
  ahead of the node waits for it.
- **Once per cluster.** Reactors, jobs and routines are durable consumers shared by the nodes, so each runs
  once; `projection.AfterCommit` hooks run on every node, as before. The dev mailbox is shared over core NATS
  (`app.dev.mail`), so a link mailed by one node can be read from any. Rate limits default to NATS KV
  whenever there are peers (an embedded cluster as well as `APP_NATS_URL`); before, an embedded cluster
  counted per node, so it allowed the limit once per node.
- **`make cluster`** (`cmd/cluster`, `internal/tools/cluster`) runs n processes of `bin/app`, each with its
  own data directory, behind a load balancer with no stickiness: each request goes to the next node that
  answers `/readyz`, and a request without a body that finds its node gone moves on to the next. Kill a node
  and the app carries on.
- **Tests.** `kerneltest.Cluster` boots n in-process nodes. `TestCluster` covers live edits across nodes, an
  invite mailed exactly once, read-your-writes against a node held behind, and losing a node. The e2e test
  `TestTabsOnDifferentNodesShareLiveEdits` has two browsers on different nodes editing together; when one
  node stops, its tab carries on through another. Booting a cluster takes 4–25 s (JetStream elections), so
  the Go tests share one.
- **Bench** (`make bench`, `cmd/loadgen`; Apple M-series laptop, 12 cores, macOS; the nodes and the load
  generator on the same machine). Streams are signed-in tabs in one workspace, so every event goes to every
  stream; each event is a real 2.2 KB row partial; latency runs from sending the action to each tab's copy.

  | | 1 node (JetStream R1) | 3 nodes (R3) |
  |---|---|---|
  | Open streams | 10,000 in 0.38 s | 9,000 (3,000 per node) in 0.39 s |
  | Memory per stream | 54 KB | 58 KB |
  | Fan-out, 100 events at 10/s | 1,000,000 deliveries, none lost | 900,000 deliveries, none lost |
  | Delivery latency | p50 23 ms, p99 56 ms | p50 20 ms, p99 39 ms |
  | Writes (64 writers, read-your-writes) | 10,900 actions/s, p99 11 ms | 7,800 actions/s, p99 32 ms |

  Further runs: 30,000 streams on three nodes at 1 event/s delivered everything (p99 485 ms); past about
  100,000 deliveries per second (streams × rate) this one machine runs out of kernel socket buffers (both
  ends of every stream share them) and starts dropping streams. That is a limit of benchmarking on one
  laptop, so real nodes carry more. Gzipped streams cost 175 KB each instead of 61 KB and slowed delivery
  (p99 35 ms instead of 26 ms at 3,000 streams), hence D36. Writes are bounded by the commit (an append, the
  projection, and the wait for it); R3 adds a quorum write. A delivery's cost is mostly the write syscall to
  each socket.
- **Profiling.** `go build -tags pprof ./cmd/app` adds `net/http/pprof` on its own listener
  (`APP_PPROF_ADDR`, default `localhost:6060`); untagged builds don't contain it.

## 11. Known gaps and choices to revisit

The backlog: rough edges each milestone left on purpose, and choices worth a second look. Each line names
the milestone that found it. Take items from here, and remove them when they're fixed.

### Gaps

**Identity and UI**
- Presence dots aren't live: they show who was there when the page rendered. (M2)
- Expired invites aren't cleaned up. (M2)
- The passkey button stays disabled while the browser's autofill prompt is open. (M2)
- Command palette search is a substring match, not fuzzy. (M3)
- Re-ranking several notes at once streams one update per note. (M3)

**Offline**
- Background Sync is Chromium-only; elsewhere the outbox flushes when a page is open. (M4)
- Attachments aren't queued offline (the outbox doesn't hold multipart forms). (M6)
- The offline fallback page is cached in one language. (M6)

**Agent**
- Views refresh only when their conversation does. (M5)
- Proposals show the tool's arguments as raw JSON. (M5)
- Replies aren't rendered as Markdown. (M5)
- MCP clients aren't told how a proposal was decided. (M5)
- MCP uses static bearer keys, not OAuth. (M5)
- Models' thinking output is discarded. (M5)
- There's no token or cost cap per run, person or workspace. (M5)
- Routines: the only sign of a pending proposal is the dot in the conversation list; every routine uses
  the default model; there's no edit UI (remove and add again); a routine whose owner left the workspace is
  skipped silently. (M6)
- Routine time zones need the server's tz database, or `import _ "time/tzdata"` (about 450 KB). (M6)

**Languages**
- Battery pages (auth, tenancy, agent, telemetry) are English apart from the header. (M6)
- Dates and numbers aren't formatted per language. (M6)

**Jobs and uploads**
- Dead letters can be listed and retried from code only (`Dead`, `Retry`), with no page. (M6)
- Range requests work with the directory store only, not NATS or S3. (M6)

**Cluster and scale**
- Booting a new cluster takes 4–25 s (JetStream leader elections), so Go tests share one cluster. (M7)
- On macOS, thousands of connections dropping at once can crash a node: each closing socket briefly holds an
  OS thread, and the per-process limit is 4,096. `cmd/loadgen` limits its own closes; the server doesn't,
  since production runs on Linux. (M7)
- One node with 10,000 streams delivers at p99 56 ms, just over the 50 ms aimed for (measured on one laptop
  with the load generator). (M7)
- Every bench number comes from one laptop; nothing has been measured across separate machines. (M7)
- `make cluster`'s load balancer is for local use only. (M7)

### Choices to revisit

- `jobs/cron.go` is a copy of nats-server's cron parser, kept in step with NATS by hand. (M6)
- Routines always propose, whatever a tool's autonomy: deliberately strict. (M6)
- `catalog.Success` takes either a message key or plain text, which is slightly ambiguous. (M6)
- The `seen` wait gives up after 2 s and serves the page anyway (logging "projection lagging"). (M7)
- Streams are replicated to 3 nodes by default; in the bench, a 3-node cluster writes about 30% slower than
  one node (7,800 vs 10,900 actions/s). (M7)
- The rate limiter fails open when NATS KV is unavailable. (M2)
