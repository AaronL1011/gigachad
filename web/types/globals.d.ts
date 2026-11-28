import type { Htmx } from "../vendor/htmx/htmx.d.ts";

declare global {
  /** htmx is loaded as a classic deferred script (vendor.js) and lives on window. */
  var htmx: Htmx;
}
