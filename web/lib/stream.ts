/**
 * The live stream, client side. htmx's SSE extension connects, reconnects and resumes
 * with Last-Event-ID, and unnamed messages morph HTML partials into the page. This
 * module adds the rest:
 *
 *  - `stream.reset` (the gap since we left is too old to replay): reload the page.
 *  - Typed access to named JSON events for web components:
 *
 *      on("notes.created.v1", (e) => console.log(e.data.title), { signal });
 *
 *  - A `stream:state` event (`live` | `connecting` | `offline`) for UI such as
 *    <connection-status>.
 */
import type { Envelope, EventName } from "../gen/catalog.ts";

export type StreamState = "live" | "connecting" | "offline";

let state: StreamState = "connecting";

export function streamState(): StreamState {
  return state;
}

function setState(next: StreamState): void {
  if (next === state) return;
  state = next;
  document.dispatchEvent(new CustomEvent<StreamState>("stream:state", { detail: next }));
}

/** Subscribe to a typed event from any stream opened with `json=1`. */
export function on<N extends EventName>(
  name: N,
  fn: (e: Envelope<N>) => void,
  opts: { signal?: AbortSignal } = {},
): void {
  document.addEventListener(
    name,
    (e) => {
      const detail = (e as CustomEvent<{ data: string }>).detail;
      fn(JSON.parse(detail.data) as Envelope<N>);
    },
    opts.signal ? { signal: opts.signal } : {},
  );
}

export function installStream(): void {
  let connected = false;
  const derive = (): StreamState => (!navigator.onLine ? "offline" : connected ? "live" : "connecting");
  const on = (name: string, up: boolean | null): void =>
    document.addEventListener(name, () => {
      if (up !== null) connected = up;
      setState(derive());
    });
  document.addEventListener("stream.reset", () => location.reload());
  on("htmx:sse:after:connection", true);
  on("htmx:sse:before:connection", false);
  on("htmx:sse:error", false);
  on("htmx:sse:close", false);
  window.addEventListener("offline", () => setState(derive()));
  window.addEventListener("online", () => setState(derive()));
}
