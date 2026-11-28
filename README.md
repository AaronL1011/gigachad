# bootstrap-template

A hyper-minimal, performant, scalable web stack template. Go on the server, hypermedia
(htmx 4) on the client, vanilla web components where interaction quality demands it, and
every message a well-known, versioned Go struct.

> **Status:** M0 (skeleton) and M1 (core: catalog, event log, projections, streaming) are complete.
> See [PLAN.md](PLAN.md) for the architecture and milestones.

The template ships mechanisms, not product features. Apps are generated from it and own
their copy. The only domain code here is `internal/app/example`, a small deletable notes
module that exercises everything end to end. Run `make dev` and open `/example` in two tabs.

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

## Writing a module

Copy `internal/app/example`:

| File | Role |
|------|------|
| `catalog.go`   | action and event structs, `Validate()`, registration |
| `handle.go`    | deciders: read state, `Expect`, `Emit` (unit-tested with a fake reader) |
| `project.go`   | events → SQLite rows (`projection.On`) |
| `migrations/`  | `NNNN_name.sql`, applied at start |
| `queries.sql`  | sqlc queries → typed `store/` package (add the module to `sqlc.yaml`) |
| `views.templ`  | pages and stream partials (`<hx-partial>`) |
| `example.go`   | `Module()`: wiring, routes, `stream.On` renderers |

Then add one line to `cmd/app/main.go`. `internal/platform/kerneltest` boots a real kernel
(embedded NATS, SQLite, HTTP) per test for end-to-end checks.

## Workflow

| Command        | What it does |
|----------------|--------------|
| `make dev`     | Live reload: Go/templ changes restart the server, CSS hot-swaps, JS reloads |
| `make gen`     | Generate code: templ, sqlc, catalog → TS types + JSON Schema |
| `make check`   | gofmt, templ fmt, go vet, golangci-lint, tsc (TS 7), Biome, govulncheck |
| `make test`    | Tests with the race detector |
| `make budget`  | Build, boot and measure against the budgets below. Fails if any is over |
| `make build`   | Static, CGO-free binary with embedded, precompressed assets → `bin/app` |
| `make ci`      | `check` + `test` + `budget` |

## Budgets (enforced)

| Budget | Limit | M1 actual |
|--------|-------|-----------|
| JS, first route (gzip) | 30 KB | 15.9 KB (htmx 4 + SSE ext + platform client) |
| CSS, first route (gzip) | 10 KB | 3.3 KB |
| Binary | 30 MB | 20.8 MB (embedded NATS JetStream + pure-Go SQLite) |
| Cold start → ready | 50 ms | ~24 ms (incl. JetStream boot, migrations, projector catch-up) |
| HTML p99 (local) | 10 ms | 0.3 ms |

## Layout

```
cmd/app            composition root (one line per module)
cmd/dev            development loop
cmd/webbuild       esbuild (Go API) → web/dist
cmd/budget         budget enforcement
internal/platform  kernel, config, httpx, assets, devreload
                   catalog, action, eventlog, bus, db, projection, stream, codegen, id, identity
                   kerneltest (end-to-end harness for module tests)
internal/ui        page shell and shared templ components
internal/app       feature modules (one folder each)
web/               styles (layered vanilla CSS), components (TS custom elements), lib (client
                   runtime: actions, stream, ids), gen (generated types), vendored htmx
```

## Configuration

All configuration comes from the environment (see `.env.example`): `APP_ENV`, `APP_ADDR`,
`APP_PUBLIC_URL`, `APP_DATA_DIR`, `APP_LOG_LEVEL`, `APP_SHUTDOWN_TIMEOUT`, `APP_NATS_URL`
(join an external NATS cluster instead of embedding one), `APP_NODE`.

## License

MIT
