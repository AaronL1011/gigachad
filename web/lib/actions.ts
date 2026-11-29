/**
 * Actions from script: typed against the generated catalog, so a payload that
 * doesn't match the Go struct is a compile error.
 *
 *   await send("notes.create.v1", { title: "Hello" });
 *
 * The same endpoint serves htmx forms. Those get an Idempotency-Key per submission
 * from the hook below (form behaviours live in forms.ts).
 */
import type { ActionName, Actions } from "../gen/catalog.ts";
import { uuidv7 } from "./id.ts";

export interface ActionResult {
  action_id: string;
  seq: number;
  duplicate: boolean;
}

export interface ActionErrorBody {
  code:
    | "invalid"
    | "not_found"
    | "forbidden"
    | "unauthorized"
    | "conflict"
    | "too_many"
    | "unavailable"
    | "internal";
  message: string;
  fields?: Record<string, string>;
  retry_after?: number;
}

export class ActionError extends Error {
  readonly code: ActionErrorBody["code"];
  readonly fields: Record<string, string>;
  readonly status: number;

  constructor(body: ActionErrorBody, status: number) {
    super(body.message);
    this.name = "ActionError";
    this.code = body.code;
    this.fields = body.fields ?? {};
    this.status = status;
  }
}

/** Run an action. Pass `key` to make retries of the same intent idempotent. */
export function send<N extends ActionName>(
  name: N,
  payload: Actions[N],
  opts: { key?: string; signal?: AbortSignal } = {},
): Promise<ActionResult> {
  return post(name, payload, opts);
}

/**
 * Run an action by a name known only at runtime (generic components such as
 * <sortable-list> take it from markup). Prefer the typed send().
 */
export async function post(
  name: string,
  payload: unknown,
  opts: { key?: string; signal?: AbortSignal } = {},
): Promise<ActionResult> {
  const res = await fetch(`/a/${name}`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json",
      "Idempotency-Key": opts.key ?? uuidv7(),
    },
    body: JSON.stringify(payload),
    ...(opts.signal ? { signal: opts.signal } : {}),
  });
  const body: unknown = await res.json().catch(() => ({
    error: { code: "unavailable", message: `Request failed (${res.status})` },
  }));
  if (!res.ok) throw new ActionError((body as { error: ActionErrorBody }).error, res.status);
  return body as ActionResult;
}

/** Gives every htmx request to an action its own Idempotency-Key. Called once from app.ts. */
export function installActionHooks(): void {
  document.addEventListener("htmx:config:request", (e) => {
    const { ctx } = (
      e as CustomEvent<{ ctx: { request: { action: string; headers: Record<string, string> } } }>
    ).detail;
    if (new URL(ctx.request.action, location.href).pathname.startsWith("/a/")) {
      ctx.request.headers["Idempotency-Key"] = uuidv7();
    }
  });
}
