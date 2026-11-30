# Changelog

The template was built in milestones, each ending with a demo and `make ci` green. The reasons behind each
choice are in [docs/decisions](docs/decisions/); what's still rough is in [docs/backlog.md](docs/backlog.md).

## Seams for an app's own look

From the first generated app (Tandem): `web/theme/` style layers (with fonts and images from CSS),
`kernel.Brand` (name and colours in the shell, titles, a generated manifest, emails and passkey prompts),
`kernel.Shell` (an app-owned frame for every page), and `kernel.Messages` (overrides of platform wording,
checked at boot). The default shell loses the stack footer. `cmd/fresh -out` generates a real app from an
unpublished checkout. Auth and tenancy pages, emails, toasts and palette commands take their wording from
messages, so an app can reword them ("workspace" → "household"). Named header items let an app's shell
place the tenant switcher and account menu. `web/app/app.ts` is the app's own client code. `rank.Move`
(a move with rank repair, from the example's handler) serves any ranked list. A synced collection can be
shown in groups (`data-group`, one root per group), and `ui.ToastWith` is a toast with its own markup, such
as an Undo button. Decision 0038.

A module added to an app that already has events catches up from the log: its first migration (or one marked
`-- rebuild`) replays the log into its projections on start, and `reactor.FromStart()` makes a reactor cover
events from before it existed. Decision 0039.

`dates`: calendar days (a `Day` without a time zone, the day it is somewhere, week starts) and dates and
times in the reader's language, from messages: "Tomorrow", "Thu", "Tue 3 Mar", "5:30 pm", "in 2 weeks".
The zone database is embedded in the binary. `ui.Ref` shows a thing's name somewhere else, and one
`ui.Renamed` partial renames every reference on a page.

Fixes: a control's own request (a live preview as you type) no longer resets its `data-reset` form, and
signing out of a page with a stream no longer lands on "/" when the stream's reset overtook the redirect. The jobs queue starts before reactors, so a reactor catching up on start can schedule
a job. The connection status no longer stays at "connecting" when the stream connected before the page's
script ran (a slow network delays the bundle; htmx starts without it). `GOOS=… GOARCH=… make build`
cross-compiles again: the target applies to the binary only, not to the generators run on the way.
On a phone, a `.grow` field in a `.cluster` starts from 12rem (`--grow-min`), so its neighbours wrap
instead of squeezing it; and the palette button hides its ⌘K hint on a touch screen. The manifest is
served in the browser's colour scheme (pages ask for `Sec-CH-Prefers-Color-Scheme`): Android paints an
installed app's navigation bar and splash screen with the manifest's colours, read at install, in both
schemes, so a phone in dark mode showed a light strip under a dark app.

## M8: docs and generation

`gonew` produces a fresh app that passes `make ci`. `make init` finishes the rename gonew can't do;
`make fresh` proves the whole path, with and without the example module. The tree is kept gonew-safe: the
tools' module file is `tools/tools.mod`, and vendored htmx moved to `web/third_party` (the module proxy drops
nested modules and `vendor/` directories). Docs: architecture, guides (new app, adding a feature, batteries,
testing, deploying), decision records and the backlog, replacing `PLAN.md`.

## M7: scale proof (`5d72bd1`)

Embedded NATS clustering (R3) with no node affinity: read-your-writes across nodes through a `seen` cookie,
streams resuming on any node, work once per cluster. `make cluster` (three nodes behind a local load
balancer) and `make bench` (SSE fan-out and actions/s, numbers in the README). Event streams are no longer
gzipped. A tab on node A sees writes from node B.

## M6: remaining batteries (`fe7ec38`)

Jobs and cron on JetStream (no leader, no polling), uploads (content-addressed per tenant; NATS, a directory
or S3), i18n (typed messages beside the code, streams rendered per locale), end-to-end OTel traces (click →
action → event → SSE) with a dev waterfall, and routines: scheduled, proposal-only agents.

## M5: agent runtime (`a86e1d2`)

Provider-neutral models from configuration (OpenAI-compatible and Anthropic adapters, presets, BYO
endpoints), the catalog as tools with per-action autonomy, queries and views, proposals, durable
event-sourced runs with token streaming, MCP for connected agents, and an eval harness.

## M4: offline sync engine (`b41baff`)

Service worker, IndexedDB outbox, server-assigned HLC clocks, per-field last-writer-wins, fractional ranks,
rebase over stream swaps, and the synced-collection API. The example works offline and converges.

## M3: client runtime, UI kit and DX (`9bab23c`)

Toasts, dialogs, confirm, command palette, hotkeys, form behaviours, a sortable list saved as ranks, the
`make new` scaffolder and the go-rod browser suite.

## M2: identity and tenancy (`1e474f0`)

Passkeys and magic links, KV sessions, email with a dev mailbox, tenants, roles and invites, action policies,
tenant-scoped streams, rate limits, presence and reactors.

## M1: core (`d4702be`)

IDs, the catalog and codegen, embedded JetStream, SQLite with per-module migrations, the checkpointed
projector, action ingress (forms and JSON, idempotency, atomic multi-event commits, optimistic concurrency,
typed errors, no-JS fallback), the stream hub with ring replay, and the example module.

## M0: skeleton (`fb8373f`)

Makefile, tool pins, kernel, config, logging, the assets pipeline, dev reload, CSS tokens and layout, and
budgets in CI.
