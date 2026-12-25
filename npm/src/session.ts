/** Names agent sessions, finds the route into one, reports what the surface it runs on supports, and reads and transfers saved conversations. */
import { call, type CallOptions } from "./rpc.js";

export type Harness = "opencode" | "antigravity" | "claude-code" | "codex" | "pi" | "cursor" | "grok" | "hermes";

/** One way to reach a harness: an interactive session, or a worker the caller launched. */
export type Surface =
  | "opencode" | "antigravity-cli" | "claude-code" | "codex-desktop" | "pi" | "grok-cli" | "hermes"
  | "cursor-sdk" | "antigravity-acp" | "claude-stream-json" | "pi-rpc" | "grok-acp";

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

/** A process that has a session open. It can change to another session at any time. */
export interface Process extends Identity {
  /** That of the gateway for every session of Hermes Agent, whichever client shows it. */
  pid: number;
  /** Tells the process from a later one with the same `pid`. Missing when the system did not tell. */
  started?: string;
  /**
   * What the session was doing: `working` on a turn, `waiting` for the user in the middle of one,
   * or `idle`. Missing when the surface does not tell, which `identity` `status` in its
   * capabilities explains.
   */
  status?: "working" | "waiting" | "idle";
}

/** What one surface tells about the sessions that processes on this machine have open. */
export interface Running {
  surface: Surface;
  /** `listed` without processes means that none was found, also when the surface needs an adapter that is not installed. */
  outcome: "listed" | "failed" | "unsupported";
  reason?: string;
  /** Can name one session more than once, and one that takes no messages, which only `connect` tells. */
  processes: Process[];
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

/**
 * Names the environment variables in which `current` finds a session. A process inherits them, so
 * remove them when you start a harness from within a session: `current` can find both otherwise.
 */
export function variables(): Promise<string[]> {
  return call("session.variables", {});
}

/** Looks on every surface for the sessions that processes on this machine have open right now. */
export function running({ env = process.env, signal }: HostOptions = {}): Promise<Running[]> {
  return call("session.running", { env }, { signal });
}

/**
 * Returns the TUI plugin that records which session an OpenCode terminal shows, for `running`.
 * Install it as `plugins/<name>/tui.ts` in OpenCode's configuration directory.
 */
export function openCodePresence(): Promise<string> {
  return call("session.openCodePresence", {});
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

/** Where one surface keeps its sessions. */
export interface Store {
  surface: Surface;
  /**
   * By harness: the configuration directory of Claude Code, `CODEX_HOME`, the directory of
   * `opencode.db`, the session directory of Pi, the `--gemini_dir` of Antigravity, `GROK_HOME`,
   * `HERMES_HOME`, and the directory given to the `JsonlLocalAgentStore` of the Cursor SDK. A session directory
   * of Pi without one folder per project gets new sessions directly, as `--session-dir` does.
   */
  dir: string;
}

/** A stored session. Whether it runs or takes messages, only `connect` tells. */
export interface Saved extends Identity {
  /**
   * The file that holds the session, alone or among others. Empty for Grok Build, which does
   * not tell it, and when only the index of Codex Desktop still has the session.
   */
  path: string;
  title?: string;
  /** The project the session works in. */
  cwd?: string;
  updated_at?: string;
}

/** A point in a saved session, from `mark`. */
export interface Reference {
  position?: string;
  /** For a session that has nothing stored yet, which `mark` does not find. */
  new?: boolean;
}

/** One input that the caller sent. It needs `id` or `before`: an earlier prompt can have the same text. */
export interface Input {
  /** The ID it was sent with, if the harness keeps it: the UUID of a message to Claude Code, or the ID that OpenCode returned. */
  id?: string;
  /** Where the session stood right before the input. */
  before?: Reference;
  /** Exactly what was sent, with everything the caller wrapped it in. */
  text?: string;
}

/** A saved session, by its ID or its path, and how much of it counts. */
export interface Selection {
  store: Store;
  id?: string;
  /** OpenCode and the Cursor SDK keep all sessions in the same files, so they need `id`. */
  path?: string;
  /** Also takes the turns that failed, were interrupted or are in progress. */
  unfinished?: boolean;
  /** An input that the caller will send again, to leave out of the context. */
  retry?: Input;
}

/** From an input to its outcome. */
export interface Turn {
  id: string;
  /** `in_progress` is a last turn without a stored outcome: it runs, or its process ended before it could store one. */
  state: "completed" | "failed" | "interrupted" | "in_progress";
}

export interface Part {
  kind: "text" | "reasoning" | "attachment" | "tool_call" | "tool_result";
  /** Missing for reasoning that only the provider can read. */
  text?: string;
  /** Of the tool, by the name its harness has for it, or of the attachment. */
  name?: string;
  /** Links a result to its call. */
  call_id?: string;
  input?: unknown;
  failed?: boolean;
}

/** One message, compaction or other entry that the harness stored. */
export interface StoredRecord {
  id: string;
  parent?: string;
  /** `summary` stands in a context for what a compaction replaced; `other` is not interpreted. */
  kind: "message" | "compaction" | "summary" | "other";
  /** `system` is what the harness tells the model about itself and its environment. */
  role?: "user" | "assistant" | "tool" | "system";
  /** An input that the user did not write. */
  synthetic?: boolean;
  /** Missing between turns. */
  turn?: string;
  time?: string;
  parts?: Part[];
  /** The stored record, with binary columns of a database in base64. Missing in a context. */
  raw?: unknown;
}

/** `unreadable` when only the provider can read the summary, or its text is missing. */
export type SummaryState = "none" | "readable" | "unreadable";

/** A point where the harness replaced the context before it. */
export interface Compaction {
  id: string;
  turn?: string;
  time?: string;
  state: SummaryState;
  summary?: string;
  /** The records kept beside the summary, in the order in which the model gets them. */
  retained?: string[];
}

/** What became of an input that the caller will send again. */
export interface Retry {
  /**
   * `excluded`: the context lacks this one input and keeps the work that followed it.
   * `not_stored`: the store lacks it, though a harness that was killed can have acted on it
   * before it stored either. `indeterminate`: neither can be shown.
   */
  outcome: "excluded" | "not_stored" | "indeterminate";
  record?: string;
  reason?: string;
}

/** What a store holds of the active branch of a session. */
export interface Conversation extends Saved {
  turns: Turn[];
  /** The stored evidence of the selected turns, including what a compaction has replaced since. */
  records: StoredRecord[];
  compactions: Compaction[];
  /** What the model would get next, in its order, without what the harness adds to every request. */
  context: {
    records: StoredRecord[];
    /** When `unreadable`, `records` lacks what the summary stood for. */
    summary: SummaryState;
    compaction?: string;
    /** Parts of the effective context that could not be restored. */
    missing?: string[];
  };
  retry?: Retry;
  /** What this reading could not interpret or guarantee. */
  limits: string[];
}

export interface Transferred {
  /**
   * `refused`: the context cannot be passed on as asked, and the store is unchanged.
   * `partly_created`: writing failed and left something in the store, but no session that opens.
   */
  outcome: "created" | "partly_created" | "refused" | "unsupported";
  reason?: string;
  /** Pi resumes it by its path, the others by its ID. */
  session?: Saved;
  retry?: Retry;
  /** What the new session lacks or holds in another form. */
  changes: string[];
  /** What APK cannot guarantee of the source or the new session. */
  unverified: string[];
}

/** Returns where a surface keeps its sessions by default. The Cursor SDK has no default. */
export function store(surface: Surface, { env = process.env, signal }: HostOptions = {}): Promise<Store> {
  return call("session.store", { env, surface }, { signal });
}

/** Lists saved sessions, the most recently changed first, up to `limit` or all. */
export function list(store: Store, { limit = 0, signal }: CallOptions & { limit?: number } = {}): Promise<Saved[]> {
  return call("session.list", { store, limit }, { signal });
}

/** Returns the selected part of a saved session without changing it. */
export function read(selection: Selection, { signal }: CallOptions = {}): Promise<Conversation> {
  return call("session.read", { selection }, { signal });
}

/** Returns where an idle session stands, right before an input whose ID its harness will not keep. */
export function mark(store: Store, session_id: string, { signal }: CallOptions = {}): Promise<Reference> {
  return call("session.mark", { store, session_id }, { signal });
}

/**
 * Writes the selected context to a new session that a worker can resume in `cwd`. It calls no
 * model and changes neither the source nor another session.
 */
export function transfer(from: Selection, to: { store: Store; cwd: string }, { signal }: CallOptions = {}): Promise<Transferred> {
  return call("session.transfer", { from, to }, { signal });
}
