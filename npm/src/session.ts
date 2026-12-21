/** Names agent sessions, finds the route into one, and reports what the surface it runs on supports. */
import { call, type CallOptions } from "./rpc.js";

export type Harness = "opencode" | "antigravity" | "claude-code" | "codex" | "pi" | "cursor";

/** One way to reach a harness: an interactive session, or a worker the caller launched. */
export type Surface =
  | "opencode" | "antigravity-cli" | "claude-code" | "codex-desktop" | "pi"
  | "cursor-sdk" | "antigravity-acp" | "claude-stream-json" | "pi-rpc";

export interface Identity {
  harness: Harness;
  session_id: string;
}

/** Whether APK provides a feature of a protocol on a surface, and the versions that is based on. */
export interface Capability {
  protocol: string;
  feature: string;
  /** `adapter` when APK adds logic to a harness that lacks the feature. */
  support: "native" | "adapter" | "unsupported" | "unknown";
  /** The oldest version with evidence of the feature. */
  min_version?: string;
  /** The version whose live case passed. */
  verified_version?: string;
  note?: string;
}

export interface Connection extends Identity {
  surface: Surface;
  /** `closed` when the session ended, `unknown` when its state cannot be seen. */
  state: "connectable" | "closed" | "unknown";
  reason?: string;
  version?: string;
  /** What `inject` chooses from; remove rows to restrict it. */
  capabilities: Capability[];
}

export type Environment = Record<string, string | undefined>;

export interface HostOptions extends CallOptions {
  /** The environment to look for the session with, instead of that of this process. */
  env?: Environment;
}

/** Identifies the session that spawned this process. Rejects when none did, or when several could have. */
export function current({ env = process.env, signal }: HostOptions = {}): Promise<Identity> {
  return call("session.current", { env }, { signal });
}

/** Finds the route into an interactive session without sending input. */
export function connect({ harness, session_id }: Identity, { env = process.env, signal }: HostOptions = {}): Promise<Connection> {
  return call("session.connect", { env, identity: { harness, session_id } }, { signal });
}

/** Reports what a surface supports. Without a version of the harness, no version is checked. */
export function capabilities(surface: Surface, version?: string): Promise<Capability[]> {
  return call("session.capabilities", { surface, version });
}

/** Whether APK provides the feature. */
export function supports(capabilities: Capability[], protocol: string, feature: string): boolean {
  const row = capabilities.find((row) => row.protocol === protocol && row.feature === feature);
  return row?.support === "native" || row?.support === "adapter";
}
