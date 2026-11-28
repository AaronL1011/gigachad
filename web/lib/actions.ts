/**
 * Actions from script: typed against the generated catalog, so a payload that
 * doesn't match the Go struct is a compile error.
 *
 *   await send("notes.create.v1", { title: "Hello" });
 *
 * The same endpoint serves htmx forms. Those get an Idempotency-Key per submission
 * from the hook below, and `data-reset` forms clear themselves after a success.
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
export async function send<N extends ActionName>(
  name: N,
  payload: Actions[N],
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
  const body: unknown = await res.json();
  if (!res.ok) throw new ActionError((body as { error: ActionErrorBody }).error, res.status);
  return body as ActionResult;
}

/** Installs the htmx conventions for action forms. Called once from app.ts. */
export function installActionHooks(): void {
  document.addEventListener("htmx:config:request", (e) => {
    const { ctx } = (
      e as CustomEvent<{ ctx: { request: { action: string; headers: Record<string, string> } } }>
    ).detail;
    if (new URL(ctx.request.action, location.href).pathname.startsWith("/a/")) {
      ctx.request.headers["Idempotency-Key"] = uuidv7();
    }
  });
  document.addEventListener("htmx:after:request", (e) => {
    const { ctx } = (e as CustomEvent<{ ctx: { sourceElement: Element; response?: { status: number } } }>)
      .detail;
    const form = ctx.sourceElement.closest("form");
    const status = ctx.response?.status ?? 0;
    if (form?.hasAttribute("data-reset") && status >= 200 && status < 300) form.reset();
  });
}
