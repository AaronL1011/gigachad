import { BaseElement, define } from "../lib/element.ts";

/**
 * <connection-status> reflects network reachability as `data-state="online|offline"`.
 * In M1 it will also reflect the event stream's state.
 *
 *   <connection-status>Online</connection-status>
 */
export class ConnectionStatus extends BaseElement {
  protected connected(signal: AbortSignal): void {
    const update = (): void => {
      const online = navigator.onLine;
      this.dataset.state = online ? "online" : "offline";
      this.textContent = online ? "Online" : "Offline";
    };
    window.addEventListener("online", update, { signal });
    window.addEventListener("offline", update, { signal });
    update();
  }
}

define("connection-status", ConnectionStatus);

declare global {
  interface HTMLElementTagNameMap {
    "connection-status": ConnectionStatus;
  }
}
