# bootstrap-template — Plan

A hyper-minimal, performant, scalable web stack template. Go on the server, hypermedia (htmx 4) on the client,
vanilla web components where interaction quality demands it, and **every message in the system is a
well-known, versioned Go struct**.

Showcase app: **an agentic, multi-user task manager** — natural language drives a typed action catalog that
manages tasks and composes the user's dashboard from a fixed set of views.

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
| Client storage     | IndexedDB (tiny wrapper): snapshot + outbox + cursor                   |
| Offline            | Hand-written Service Worker (~150 LoC)                                 |
| CSS                | Vanilla: `@layer`, nesting, `@container`, `:has()`, OKLCH tokens. No build. |
| IDs / clocks       | UUIDv7 for IDs; Hybrid Logical Clocks for conflict ordering            |
| Auth               | Passkeys (go-webauthn) + magic-link fallback; `__Host-` session cookies |
| CSRF               | Go `http.CrossOriginProtection` (Fetch Metadata) + SameSite            |
| LLM                | Provider-neutral interface; raw `net/http` OpenAI-compatible adapter (default: OpenRouter; also covers Ollama/vLLM) + `fake` |
| Observability      | OpenTelemetry (traces + metrics), slog bridge, trace context carried in envelopes |
| Tooling            | Plain `Makefile`; Go `tool` directives pin all Go tools (`go tool templ`, `go tool sqlc`, …) |
| E2E                | go-rod (Go-native browser automation, CDP network emulation for offline tests) |

**Node is never needed to build or run the app.** It is used only by `make check`, for TypeScript 7 (`tsc`,
the native compiler) type-checking and Biome for TS lint/format.

---

## 3. Architecture

```
            ┌───────────── browser tab ─────────────┐
            │ htmx 4 ── forms/links ──┐              │
            │ <web-components> ──┐    │              │
            │  IndexedDB store   │    │              │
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
// internal/app/tasks/catalog.go
type CreateTask struct {
    WorkspaceID uuid.UUID `json:"workspace_id"`
    Title       string    `json:"title"       jsonschema:"description=Short task title,maxLength=200"`
    Due         *Date     `json:"due,omitempty"`
    Status      Status    `json:"status,omitempty" jsonschema:"enum=todo,enum=doing,enum=done"`
}
func (a CreateTask) Validate() error { ... } // explicit; no reflection-magic validator

type TaskCreated struct { TaskID uuid.UUID; Title string; Rank Rank; ... }

func Register(c *catalog.Catalog) {
    catalog.Action[CreateTask](c, "tasks.create.v1",
        catalog.Doc("Create a task in a workspace"),
        catalog.Policy(auth.Member),        // authorization lives beside the action
        catalog.AgentTool(),                // exposed to the LLM as a tool
        catalog.Handle(handleCreate))
    catalog.Event[TaskCreated](c, "tasks.created.v1")
}
```

- **Names are versioned** (`domain.verb.vN`), and the name maps directly to a NATS subject:
  `ws.<workspace>.tasks.created.v1`.
- **Envelope** (`internal/platform/catalog/envelope.go`): `ID, Name, Workspace, Actor, HLC, CausationID,
  CorrelationID, IdempotencyKey, TraceParent, Data`.
- **Handlers are pure deciders**, `func(ctx, State, Action) ([]Event, error)`, so tests read as given/when/then
  with no I/O.
- **One tag set.** `json` tags drive JSON, form decoding (htmx posts forms) and JSON Schema. There are no
  parallel `form:` tags.
- **Codegen (`make gen`):**
  - `web/gen/catalog.ts`: TS types for every action and event, plus a discriminated union of wire events and
    typed `dispatch(name, payload)` / `on(name, handler)` helpers.
  - `internal/gen/schemas.json`: JSON Schemas, which are the agent's tool definitions.
  - `internal/gen/subjects.go`: subject constants.
  - i18n keys, typed in both Go and TS.

### 3.3 Wire protocol

- **Client → server:** `POST /a/{name}`.
  - Body: `application/x-www-form-urlencoded` (htmx) or `application/json` (components, outbox).
  - Headers: `Idempotency-Key` (client UUIDv7) and `X-HLC`.
  - Response: an HTML fragment (htmx) or `{"ok":true,"seq":123}` (JSON). Duplicates return the stored result.
- **Server → client:** `GET /stream`, opened with `hx-sse:connect`, one per tab.
  - Unnamed `data:` messages carry **HTML** (`<hx-partial hx-target=…>` / `hx-swap-oob`) and are swapped by
    htmx, which morphs them in.
  - Named messages (`event: tasks.updated.v1`) carry **typed JSON**. htmx dispatches them as DOM events, and web
    components consume them through generated types.
  - `id:` is the JetStream sequence. On reconnect, htmx sends `Last-Event-ID` and the server replays from the log.
    The client dedupes by sequence.
  - Heartbeats and `retry:` hints; `pauseOnBackground` stays on (it saves battery and connections).
- Long-running request streams (agent replies) use htmx's SSE-on-POST: tokens are appended with `beforeend`, and
  `hx:release` frees the UI early.

### 3.4 Offline and sync

| Layer   | Behaviour |
|---------|-----------|
| SW      | Precache hashed static assets and the app shell. HTML navigations are network-first with a cached fallback. Background Sync where supported; otherwise replay on `online`, `visibilitychange` and SW start. |
| Store   | IndexedDB: `snapshot` (the workspace's tasks), `outbox` (pending actions), `meta` (last seq, HLC). |
| Writes  | A component applies the action optimistically to the store, queues it in the outbox, then sends it. On ack, the entry is dropped. On a 4xx, the change is rolled back and a toast is shown. |
| Conflicts | **Per-field last-writer-wins by HLC.** Each task field carries its HLC server-side. Deletes are tombstones. Order uses **fractional indexing** (rank strings), so concurrent reorders never collide. |
| Reconcile | Authoritative events from the stream overwrite local state when their HLC is greater than or equal to the local one. Pending outbox entries are re-applied on top (rebase). |
| Scope   | Board, list, task detail, quick-add, edit, complete and reorder all work offline. Agent, settings and invites show as offline/disabled. Other pages are read-only from cache. |

HLC and rank logic exist in both Go and TS, and **shared golden test vectors** keep the two in lockstep.

### 3.5 The agent

- `llm.Provider` interface: `Stream(ctx, Request) iter.Seq2[Chunk, error]`. Chunks are text deltas,
  tool calls and usage.
- Adapters live in separate packages using raw `net/http` (no SDKs): `openai` (any OpenAI-compatible endpoint;
  default base URL OpenRouter, so any model is one env var away) and `fake` (scripted, for deterministic tests).
- **The tools are the catalog.** Every action marked `AgentTool()` becomes a tool with a generated schema. The
  agent acts *as the user*, so the same policies and validation apply and the agent can never do more than the
  user could.
- **Dashboard composition:** a fixed catalog of typed `ViewSpec`s (`Kanban`, `List`, `Today`, `Timeline`, `Focus`,
  `Stats`), each with a typed `Filter`, `GroupBy`, `Sort` and `Size`. The agent calls `dashboard.compose.v1` with
  `[]Panel`. The server renders it with templ and every open tab morphs to the new layout.
- **Runs are durable jobs** on JetStream: they survive node loss and are resumable. Token deltas are published on
  core NATS (ephemeral) to `agent.<run>.delta` and streamed to the tab.
- **Autonomy:** two modes.
  - *On request:* the agent acts on user prompts. Destructive actions (delete, bulk move, reassign) come back as
    a *proposal* the user confirms. Proposals are a typed action too.
  - *Background suggestions:* scheduled jobs (e.g. a daily plan, stale-task triage, overdue nudges) run the
    agent with **proposal-only** permissions. Results appear as a suggestions panel/notification and are never
    applied without a click.
- An eval harness (`make eval`) replays recorded transcripts through the `fake` provider, plus an optional
  live-model run.

### 3.6 Multi-user

- Users, workspaces, memberships, roles (`owner`, `admin`, `member`, `viewer`), and email invites.
- Policies are declared on each action, so authorization is visible beside the action it guards.
- Live presence (who is viewing a workspace) uses NATS KV with a TTL. It's cheap and shows off streaming.
- The stream filters subjects to workspaces the session is a member of. Membership changes reconfigure live streams.

---

## 4. Batteries (all included, each removable)

```go
// cmd/app/main.go
func main() {
    app.Run(
        telemetry.Module(), ratelimit.Module(), auth.Module(), email.Module(),
        jobs.Module(), uploads.Module(), i18n.Module(), agent.Module(),
        workspaces.Module(), tasks.Module(), dashboard.Module(),
    )
}
```

`Module` is `interface{ Name() string; Register(*kernel.Kernel) error }`. The kernel exposes router, catalog,
bus, db, jobs, config and logger.

| Module     | Contents |
|------------|----------|
| auth       | Passkeys (register/login), magic-link fallback, sessions in NATS KV, `__Host-` cookies, CrossOriginProtection |
| email      | `Mailer` interface; SMTP adapter; **dev mailbox** (captured mail viewable at `/_dev/mail`); templ emails |
| jobs       | Typed `jobs.Register[T]`, a JetStream work queue, retries with backoff, dead-letter, cron via a leader lock in KV |
| uploads    | Streaming multipart into a `Blob` interface (local FS by default, S3-compatible adapter); size/type limits; content-addressed |
| i18n       | `messages/*.json` turned into typed keys (Go + TS); Accept-Language negotiation; plurals via x/text |
| ratelimit  | Token bucket per IP/user/action; local by default, NATS-KV-backed in cluster mode |
| telemetry  | OTel traces/metrics; OTLP exporter when configured; one trace spans **click → action → event → SSE** |
| agent      | §3.5 |

---

## 5. Repository layout

```
bootstrap-template/
├── Makefile
├── go.mod                       # includes `tool` directives (templ, sqlc, golangci-lint, govulncheck)
├── cmd/
│   ├── app/                     # main.go: wires modules (the only composition root)
│   ├── dev/                     # development loop (watch, rebuild, restart)
│   ├── webbuild/                # esbuild Go API → web/dist
│   ├── budget/                  # budget enforcement against a real binary
│   ├── gen/                     # codegen: catalog → TS, JSON Schema, subjects, i18n
│   └── loadgen/                 # SSE fan-out + action throughput generator
├── internal/
│   ├── platform/                # the kernel: small, stable, boring
│   │   ├── kernel/  httpx/  sse/  bus/  db/  catalog/  assets/  hlc/  rank/  config/
│   ├── modules/                 # batteries: auth email jobs uploads i18n ratelimit telemetry agent llm/…
│   ├── app/                     # domain features, one folder each
│   │   ├── workspaces/
│   │   ├── tasks/               # catalog.go handle.go project.go render.go queries.sql views.templ *_test.go
│   │   └── dashboard/           # ViewSpec catalog + panel renderers
│   └── gen/                     # generated Go (committed)
├── web/
│   ├── styles/                  # tokens.css base.css layout.css components.css (layers, no build)
│   ├── components/              # <task-board> <quick-add> <command-palette> <toast-stack> … (TS)
│   ├── lib/                     # store.ts outbox.ts stream.ts hlc.ts rank.ts
│   ├── sw/sw.ts
│   ├── gen/                     # generated TS (committed)
│   └── vendor/htmx.min.js       # vendored + hash-pinned
├── db/migrations/               # embedded SQL, migrated via PRAGMA user_version (no migration lib)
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
| `make gen`      | templ, sqlc, catalog codegen (TS/JSON Schema/subjects/i18n) |
| `make check`    | gofmt/templ fmt check, golangci-lint, `tsc --noEmit` (TS 7), Biome, govulncheck, **budgets** |
| `make test`     | `go test -race ./...` (+ HLC/rank golden vectors in TS) |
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
| M1 | **Catalog + bus:** envelope, catalog, embedded JetStream, SQLite + projector, action ingress, `/stream` with replay, codegen | Two tabs: create a task in one, it morphs into the other; kill the network and resume from `Last-Event-ID` |
| M2 | **Identity:** passkeys, magic link, sessions, email + dev mailbox, workspaces, roles, invites, CSRF, rate limits | Sign up with a passkey, invite a second user, both see a shared workspace |
| M3 | **Tasks domain:** tasks, labels, due dates, fractional ordering, ViewSpec panels, `<task-board>` drag-and-drop, `<command-palette>`, View Transitions | A dashboard that feels native |
| M4 | **Offline:** SW, IndexedDB store, outbox, HLC LWW, rebase, offline e2e tests | Go offline, edit and reorder, reconnect: it converges, including concurrent edits across two users |
| M5 | **Agent:** llm interface, OpenAI-compatible adapter, catalog-to-tools, durable runs, token streaming, `dashboard.compose`, proposals, scheduled suggestions | "Plan my week around the launch, show me a focus view" |
| M6 | **Remaining batteries:** jobs and cron, uploads (task attachments), i18n, end-to-end OTel traces | A trace waterfall from click to SSE |
| M7 | **Scale proof:** `make cluster`, cross-node e2e, `make bench` numbers recorded in docs | A tab on node A sees writes from node B; published fan-out numbers |
| M8 | **Docs and polish:** README, ARCHITECTURE, "add a feature in 10 minutes" guide, ADRs | — |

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

## 10. Implementation notes (from M0)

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
