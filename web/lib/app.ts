/**
 * App entry. Installs the platform's client conventions, then registers web
 * components. Keep it a list: each component registers itself.
 */
import { installActionHooks } from "./actions.ts";
import { installStream } from "./stream.ts";
import "../components/connection-status.ts";
import "../components/passkey.ts";

installActionHooks();
installStream();

// Cross-document view transitions (CSS @view-transition) reject their promises
// when skipped, e.g. by a redirect or a second navigation; nothing awaits them,
// so the browser reports an unhandled rejection. Handle them.
for (const type of ["pageswap", "pagereveal"]) {
  window.addEventListener(type, (e) => {
    const vt = (e as Event & { viewTransition?: ViewTransition | null }).viewTransition;
    vt?.ready.catch(() => {});
    vt?.finished.catch(() => {});
    vt?.updateCallbackDone.catch(() => {});
  });
}
