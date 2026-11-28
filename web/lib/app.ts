/**
 * App entry. Installs the platform's client conventions, then registers web
 * components. Keep it a list: each component registers itself.
 */
import { installActionHooks } from "./actions.ts";
import { installStream } from "./stream.ts";
import "../components/connection-status.ts";

installActionHooks();
installStream();
