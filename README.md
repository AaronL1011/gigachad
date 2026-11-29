# bootstrap-template

A hyper-minimal, performant, scalable web stack template. Go on the server, hypermedia
(htmx 4) on the client, vanilla web components where interaction quality demands it, and
every message a well-known, versioned Go struct.

> **Status:** M0 (skeleton), M1 (core: catalog, event log, projections, streaming), M2
> (identity and tenancy) and M3 (UI kit, `make new`, browser e2e) are complete.
> See [PLAN.md](PLAN.md) for the architecture and milestones.

The template ships mechanisms, not product features. Apps are generated from it and own
their copy. The only domain code here is `internal/app/example`, a small deletable notes
module that exercises everything end to end. Run `make dev`, sign in (the link lands in
the dev mailbox at `/_dev/mail`), create a workspace, invite a second address and open
`/example` as both users.

## Quick start

```sh
make dev      # http://localhost:8080, with live reload
```

Requires Go (the right toolchain is fetched automatically from `go.mod`). Node is only
needed for `make check`.

## How a change flows

```
form / htmx / send() ──POST /a/{name}──▶ decode + Validate()       (one Go struct; form or JSON)
                                         handler(ctx, cmd, action)  reads SQLite, cmd.Expect(v), cmd.Emit(e)
                                         JetStream append           atomic batch, optimistic concurrency, dedup
                                         projector → SQLite         exactly once, checkpoint in the same tx
                                         stream hub → GET /stream   rendered once, morphed into every tab
```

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
| `<sortable-list action=…>` | drag or keyboard reordering, saved as a fractional rank (`internal/platform/rank`), optimistic with rollback |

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

Then add one line to `internal/app/app.go`. `internal/platform/kerneltest` boots a real
kernel (embedded NATS, SQLite, HTTP) per test for end-to-end checks, and
`internal/modules/auth/authtest` signs test clients in as different users. Page routes
that need a workspace use `k.RequireMember(handler)`, and per-role markup differences use
CSS (`data-write` controls are hidden from viewers).

## Workflow

| Command        | What it does |
|----------------|--------------|
| `make dev`     | Live reload: Go/templ changes restart the server, CSS hot-swaps, JS reloads |
| `make gen`     | Generate code: templ, sqlc, catalog → TS types + JSON Schema |
| `make check`   | gofmt, templ fmt, go vet, golangci-lint, tsc (TS 7), Biome, govulncheck |
| `make test`    | Tests with the race detector |
| `make e2e`     | Browser tests (`e2e/`, go-rod + local Chrome); `E2E_HEADFUL=1` to watch, `E2E_SHOTS=dir` for screenshots |
| `make new name=x` | Scaffold a module |
| `make budget`  | Build, boot and measure against the budgets below. Fails if any is over |
| `make build`   | Static, CGO-free binary with embedded, precompressed assets → `bin/app` |
| `make ci`      | `check` + `test` + `budget` + `e2e` |

## Budgets (enforced)

| Budget | Limit | M3 actual |
|--------|-------|-----------|
| JS, first route (gzip) | 30 KB | 22.4 KB (htmx 4 + SSE ext + platform client + UI kit + passkeys) |
| CSS, first route (gzip) | 10 KB | 4.2 KB |
| HTML, first route (gzip) | 14 KB | 1.6 KB |
| Binary | 30 MB | 23.8 MB (embedded NATS JetStream + pure-Go SQLite + WebAuthn) |
| Cold start → ready | 50 ms | ~26 ms (incl. JetStream boot, KV buckets, migrations, catch-up) |
| HTML p99 (local) | 10 ms | 0.3 ms |

## Layout

```
cmd/app            the binary (runs internal/app.Modules)
cmd/dev            development loop
cmd/webbuild       esbuild (Go API) → web/dist
cmd/budget         budget enforcement
cmd/new            module scaffolder (make new; templates in internal/tools/scaffold)
e2e/               browser tests: e2e.Start, Member/SignIn/Visitor pages, console-error checks
internal/platform  kernel, config, httpx, assets, devreload
                   catalog, action, eventlog, bus, db, projection, reactor, stream, codegen,
                   id, identity, limit, mail, presence, rank
                   kerneltest (end-to-end harness for module tests)
internal/modules   batteries: auth, email, ratelimit, tenancy (one folder each, removable)
internal/ui        page shell and shared templ components
internal/app       app.go (the module list) and feature modules (one folder each)
web/               styles (layered vanilla CSS), components (TS custom elements: toasts, palette,
                   sortable list, …), lib (client runtime: actions, forms, dialogs, hotkeys,
                   stream), gen (generated types), vendored htmx
```

## Configuration

All configuration comes from the environment (see `.env.example`): `APP_ENV`, `APP_ADDR`,
`APP_PUBLIC_URL`, `APP_DATA_DIR`, `APP_LOG_LEVEL`, `APP_SHUTDOWN_TIMEOUT`, `APP_NATS_URL`
(join an external NATS cluster instead of embedding one), `APP_NODE`.

Batteries: `APP_NAME`, `APP_SESSION_TTL` (auth); `APP_SMTP_URL`, `APP_MAIL_FROM` (email;
without SMTP, dev and test capture mail at `/_dev/mail`); `APP_RATELIMIT`,
`APP_RATELIMIT_POST`, `APP_CLIENT_IP_HEADER` (ratelimit). Passkeys need a domain
(`localhost` works); on a bare IP only magic links are offered.

## License

MIT
