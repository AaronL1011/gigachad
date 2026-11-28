# bootstrap-template

A hyper-minimal, performant, scalable web stack template. Go on the server, hypermedia
(htmx 4) on the client, vanilla web components where interaction quality demands it, and
every message a well-known, versioned Go struct.

> **Status:** M0 (skeleton) is complete. See [PLAN.md](PLAN.md) for the architecture and milestones.

## Quick start

```sh
make dev      # http://localhost:8080, with live reload
```

Requires Go (the right toolchain is fetched automatically from `go.mod`). Node is only
needed for `make check`.

## Workflow

| Command        | What it does |
|----------------|--------------|
| `make dev`     | Live reload: Go/templ changes restart the server, CSS hot-swaps, JS reloads |
| `make gen`     | Generate code (templ) |
| `make check`   | gofmt, templ fmt, go vet, golangci-lint, tsc (TS 7), Biome, govulncheck |
| `make test`    | Tests with the race detector |
| `make budget`  | Build, boot and measure against the budgets below. Fails if any is over |
| `make build`   | Static, CGO-free binary with embedded, precompressed assets → `bin/app` |
| `make ci`      | `check` + `test` + `budget` |

## Budgets (enforced)

| Budget | Limit | M0 actual |
|--------|-------|-----------|
| JS, first route (gzip) | 30 KB | 15.3 KB (htmx 4 + SSE ext + components) |
| CSS, first route (gzip) | 10 KB | 3.0 KB |
| Binary | 30 MB | 6.9 MB |
| Cold start → ready | 50 ms | ~5–13 ms |
| HTML p99 (local) | 10 ms | 0.4 ms |

## Layout

```
cmd/app            composition root (one line per module)
cmd/dev            development loop
cmd/webbuild       esbuild (Go API) → web/dist
cmd/budget         budget enforcement
internal/platform  kernel, config, httpx, assets, devreload
internal/ui        page shell and shared templ components
internal/app       feature modules (one folder each)
web/               styles (layered vanilla CSS), components (TS custom elements), vendored htmx
```

## Configuration

All configuration comes from the environment (see `.env.example`): `APP_ENV`, `APP_ADDR`,
`APP_PUBLIC_URL`, `APP_DATA_DIR`, `APP_LOG_LEVEL`, `APP_SHUTDOWN_TIMEOUT`.

## License

MIT
