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
| Event backbone     | Embedded NATS + JetStream (in-process; clusters later)                 |
| Storage            | SQLite (WAL, pure-Go driver `modernc.org/sqlite`) + sqlc for typed queries |
| Client storage     | IndexedDB (tiny wrapper): the outbox. The page's markup is the snapshot |
| Offline            | Hand-written Service Worker (~150 LoC): precache, saved pages, Background Sync |
| CSS                | Vanilla: `@layer`, nesting, `@container`, `:has()`, OKLCH tokens. No build. |
| IDs / clocks       | UUIDv7 for IDs; Hybrid Logical Clocks for conflict ordering            |
| Auth               | Passkeys (go-webauthn) + magic-link fallback; `__Host-` session cookies |
| CSRF               | Go `http.CrossOriginProtection` (Fetch Metadata) + SameSite            |
| LLM                | Provider-neutral interface; raw `net/http` OpenAI-compatible adapter (default: OpenRouter; also covers Ollama/vLLM) + `fake` |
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

- `llm.Provider` interface: `Stream(ctx, Request) iter.Seq2[Chunk, error]`. Chunks are text deltas,
  tool calls and usage.
- Adapters live in separate packages using raw `net/http` (no SDKs): `openai` (any OpenAI-compatible endpoint;
  default base URL OpenRouter, so any model is one env var away) and `fake` (scripted, for deterministic tests).
- **The tools are the catalog.** Every action marked `catalog.AgentTool()` becomes a tool with a generated
  schema. The agent acts *as the user*, so the same policies and validation apply and the agent can never do more
  than the user could.
- **Agent-composable UI.** Modules register typed *view specs* (a name, a parameter struct and a templ renderer).
  The agent composes layouts from them through a generic `views.compose.v1` action, and the server renders
  them. Which views exist is up to the app.
- **Runs are durable jobs** on JetStream: they survive node loss and are resumable. Token deltas are published on
  core NATS (ephemeral) and streamed to the tab.
- **Autonomy policy** is declared per action:
  - `direct`: the agent may run it.
  - `confirm`: it comes back as a typed *proposal* that the user accepts.
  - `never`: not exposed to the agent.
  - **Scheduled agents** (cron jobs) run with proposal-only rights.
- An eval harness (`make eval`) replays recorded transcripts through the `fake` provider, plus an optional
  live-model run.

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
        email.Module(), ratelimit.Module(), auth.Module(), tenancy.Module(),
        // later: telemetry, jobs, uploads, i18n, agent
        home.Module(), example.Module(),
    }
}
```

A module is `kernel.ModuleFunc{ID, Fn}`. Batteries fill kernel *ports* (`Identify`, `Scope`, `Users`, `Mailer`,
`Limiter`, `SignInPath`, `NoTenantPath`) and add header items, routes, catalog entries and reactors.

| Module     | Contents |
|------------|----------|
| auth       | Passkeys (register/login), magic-link fallback, sessions in NATS KV, `__Host-` cookies, CrossOriginProtection |
| email      | `Mailer` interface; SMTP adapter; **dev mailbox** (captured mail viewable at `/_dev/mail`); templ emails |
| jobs       | Typed `jobs.Register[T]`, a JetStream work queue, retries with backoff, dead-letter, cron via a leader lock in KV |
| uploads    | Streaming multipart into a `Blob` interface (local FS by default, S3-compatible adapter); size/type limits; content-addressed |
| i18n       | `messages/*.json` turned into typed keys (Go + TS); Accept-Language negotiation; plurals via x/text |
| ratelimit  | Token bucket per IP/user/action; local by default, NATS-KV-backed in cluster mode |
| telemetry  | OTel traces/metrics; OTLP exporter when configured; one trace spans **click → action → event → SSE** |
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
│   └── loadgen/                 # SSE fan-out + action throughput generator
├── internal/
│   ├── platform/                # the kernel: small, stable, boring
│   │   ├── kernel/ httpx/ assets/ config/ devreload/
│   │   ├── catalog/ bus/ db/ projection/ stream/ action/ id/ codegen/ hlc/ rank/
│   ├── modules/                 # batteries: auth email jobs uploads i18n ratelimit telemetry tenancy agent llm/…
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
| `make gen`      | templ + catalog codegen (`bin/app gen` → TS types, JSON Schema) |
| `make new`      | scaffold a module: `make new name=billing [item=invoice]`, then gen + its tests |
| `make check`    | gofmt/templ fmt check, golangci-lint, `tsc --noEmit` (TS 7), Biome, govulncheck, **budgets** |
| `make test`     | `go test -race ./...` |
| `make e2e`      | go-rod suite, including offline, multi-tab and cross-node scenarios |
| `make cluster`  | 3 nodes with clustered NATS behind a tiny Go reverse proxy, locally |
| `make bench`    | loadgen against single node or cluster; reports p50/p99, SSE fan-out capacity |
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
| M5 | **Agent runtime:** llm interface, OpenAI-compatible adapter, catalog→tools, autonomy policies, proposals, durable runs, token streaming, agent-composable views, scheduled agents, eval harness | Ask in natural language and the example module's actions run, streamed live |
| M6 | **Remaining batteries:** jobs and cron, uploads, i18n, end-to-end OTel traces | A trace waterfall from click to SSE |
| M7 | **Scale proof:** `make cluster`, cross-node e2e, `make bench` numbers recorded in docs | A tab on node A sees writes from node B; published fan-out numbers |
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
| D4 | LLM: one OpenAI-compatible adapter, OpenRouter by default; `fake` for tests and dev. |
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
