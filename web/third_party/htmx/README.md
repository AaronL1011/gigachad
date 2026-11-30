# Vendored htmx

htmx is vendored and pinned rather than installed from npm, so the build has no Node
dependency. `make vendor` refreshes it and verifies the checksums below.

- Version: 4.0.2
- Files: `htmx.min.js`, `hx-sse.min.js` (concatenated into `vendor.js` at build), `htmx.d.ts` (types)
