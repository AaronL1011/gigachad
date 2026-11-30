# Decisions

One record per decision that shaped the template: the context, the decision and what follows from it.
They're cited elsewhere by number, e.g. (0009). A decision is changed by a new record that supersedes it.

| # | Decision | Milestone | Status |
|---|----------|-----------|--------|
| [0001](0001-the-jetstream-log-is-the-source-of-truth.md) | The JetStream log is the source of truth | M0 | Accepted |
| [0002](0002-a-first-route-javascript-budget-of-30-kb-gzip.md) | A first-route JavaScript budget of 30 KB gzip | M0 | Accepted |
| [0003](0003-agents-act-on-request-and-on-a-schedule.md) | Agents act on request and on a schedule | M0 | Accepted |
| [0004](0004-provider-neutral-models-over-raw-http.md) | Provider-neutral models over raw HTTP | M0 | Superseded by 0028 |
| [0005](0005-node-only-for-checks.md) | Node only for checks | M0 | Accepted |
| [0006](0006-mit-licence-and-github-actions-ci-from-the-start.md) | MIT licence and GitHub Actions CI from the start | M0 | Accepted |
| [0007](0007-evergreen-browsers-progressive-enhancement-for.md) | Evergreen browsers, progressive enhancement for the new parts | M0 | Accepted |
| [0008](0008-the-template-is-the-product.md) | The template is the product | M0 | Accepted |
| [0009](0009-deciders-with-optimistic-concurrency-and-atomic.md) | Deciders with optimistic concurrency and atomic batches | M1 | Accepted |
| [0010](0010-sse-fan-out-from-the-local-projector.md) | SSE fan-out from the local projector | M1 | Accepted |
| [0011](0011-stream-partials-are-per-channel-not-per-viewer.md) | Stream partials are per channel, not per viewer | M1 | Accepted |
| [0012](0012-view-transitions-are-opt-in-per-swap.md) | View Transitions are opt-in per swap | M1 | Accepted |
| [0013](0013-identity-is-two-ports-policies-sit-on-each.md) | Identity is two ports; policies sit on each action | M2 | Accepted |
| [0014](0014-users-are-event-sourced-unique-by-derived-id.md) | Users are event-sourced, unique by derived ID | M2 | Accepted |
| [0015](0015-memberships-live-on-the-tenant-s-aggregate.md) | Memberships live on the tenant's aggregate | M2 | Accepted |
| [0016](0016-invites-carry-no-secret.md) | Invites carry no secret | M2 | Accepted |
| [0017](0017-the-current-tenant-is-a-cookie-one-per-session.md) | The current tenant is a cookie, one per session | M2 | Accepted |
| [0018](0018-action-responses-carry-only-toasts.md) | Action responses carry only toasts | M3 | Accepted |
| [0019](0019-order-is-a-fractional-rank.md) | Order is a fractional rank | M3 | Accepted |
| [0020](0020-scaffolding-is-plain-text-template.md) | Scaffolding is plain text/template | M3 | Accepted |
| [0021](0021-offline-state-is-an-overlay-on-the-server-s.md) | Offline state is an overlay on the server's markup | M4 | Accepted |
| [0022](0022-clocks-and-ranks-are-assigned-by-the-server.md) | Clocks and ranks are assigned by the server | M4 | Accepted |
| [0023](0023-queued-changes-are-scoped-to-their-session.md) | Queued changes are scoped to their session | M4 | Accepted |
| [0024](0024-actions-run-to-completion.md) | Actions run to completion | M4 | Accepted |
| [0025](0025-agent-runs-are-event-sourced-conversations.md) | Agent runs are event-sourced conversations | M5 | Accepted |
| [0026](0026-agent-views-are-queries.md) | Agent views are queries | M5 | Accepted |
| [0027](0027-bring-your-own-agents-through-mcp.md) | Bring-your-own agents through MCP | M5 | Accepted |
| [0028](0028-models-are-configuration.md) | Models are configuration | M5 | Accepted |
| [0029](0029-an-agent-is-always-someone-s.md) | An agent is always someone's | M5 | Accepted |
| [0030](0030-jobs-are-a-jetstream-work-queue-with-message.md) | Jobs are a JetStream work queue with message schedules | M6 | Accepted |
| [0031](0031-telemetry-exports-otlp-http-json-with-our-own.md) | Telemetry exports OTLP/HTTP JSON with our own exporters | M6 | Accepted |
| [0032](0032-uploads-are-content-addressed-per-tenant.md) | Uploads are content-addressed per tenant | M6 | Accepted |
| [0033](0033-messages-live-beside-the-code-generated-into.md) | Messages live beside the code, generated into types | M6 | Accepted |
| [0034](0034-scheduled-agents-are-routines-that-propose.md) | Scheduled agents are routines that propose | M6 | Accepted |
| [0035](0035-a-cluster-is-the-same-binary-without-affinity.md) | A cluster is the same binary, without affinity | M7 | Accepted |
| [0036](0036-event-streams-aren-t-compressed.md) | Event streams aren't compressed | M7 | Accepted |
| [0037](0037-apps-are-generated-with-gonew-the-tree-stays.md) | Apps are generated with gonew; the tree stays gonew-safe | M8 | Accepted |
| [0038](0038-an-app-s-look-comes-in-through-seams.md) | An app's look comes in through seams, not edits | Tandem | Accepted |
| [0039](0039-a-module-added-later-catches-up-from-the-log.md) | A module added later catches up from the log | Tandem | Accepted |
