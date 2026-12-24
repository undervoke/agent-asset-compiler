/** Injects input into agent sessions and reports what is known about its acceptance. */
import { randomUUID } from "node:crypto";
import { call, Ended, writers, type CallOptions } from "./rpc.js";
import type { Capability, Compaction, Connection, HostOptions, Selection, Surface } from "./session.js";
import type { Run, SummarizingAgent, SummaryRun } from "./message/cursor.mjs";

/** Orders the timings: `steer`, the default, prefers the running turn, and `queue` avoids interrupting it. */
export type Preference = "steer" | "queue";

export interface Message {
  /** A UUID that identifies the message in receipts. Generated when missing. */
  id?: string;
  text: string;
  delivery?: Preference;
}

/** What is known about one message. It is plain data, which a caller can store for `recheck`. */
export interface Receipt {
  message_id: string;
  /** The ID of the message inside the harness, when it has one. */
  native_id?: string;
  preference: Preference;
  /** When the session takes the message while a turn runs: `unknown` is the harness's own default. */
  timing: "interrupt" | "next_action" | "next_turn" | "unknown";
  submitted: boolean;
  submitted_at: string;
  /** `unknown` means the message may have arrived: `recheck` it instead of sending it again. */
  outcome: "accepted" | "rejected" | "unknown";
  evidence: string;
  /** What APK did to make an idle session process the message. It says nothing about acceptance. */
  wake: { outcome: "implicit" | "requested" | "failed" | "not_attempted"; detail?: string };
}

/** Rejects a message before it is sent: the session has no open route. */
export interface NotConnectableError extends Error {
  code: "not_connectable";
}

/** What became of one compaction request. */
export type CompactOutcome = "completed" | "nothing_to_compact" | "failed" | "cancelled" | "unknown";

/** What became of one `compactIdle` request. */
export interface IdleCompacted {
  /** `refused` means the session was not idle, and `unsupported` that nothing was sent. */
  outcome: CompactOutcome | "refused" | "unsupported";
  /** Evidence for the outcome. */
  reason?: string;
}

/** Asks a worker to compact its saved conversation now. */
export interface CompactAsk {
  /** The model to write the summary, as `model.list` names it (provider/id for Pi). Empty keeps the worker's model. */
  model?: string;
  /** Locates the saved conversation. All turns count; `retry` is rejected. */
  session: Selection;
}

/** What became of one compaction request, and what it stored. */
export interface Compacted {
  outcome: CompactOutcome;
  /** Evidence for the outcome. */
  reason?: string;
  /** The session holds records it did not hold before, which can happen also after a failure or a cancel. */
  changed: boolean;
  /** A new compaction is stored whose summary and retained messages restore the effective context. */
  transfer_ready: boolean;
  /** The new compaction, when one was stored. */
  compaction?: Compaction;
  /** The harness trimmed the transcript instead of letting a model summarize it. */
  fallback?: boolean;
  /** Evidence of model selection or configuration. */
  model_selected?: string;
  /** What this attempt could not guarantee. */
  limits: string[];
}

/**
 * Delivers one message and starts the session when it is idle. It rejects only
 * when nothing was submitted; afterwards every outcome is in the receipt.
 */
export function inject(connection: Connection, message: Message, { env = process.env, signal }: HostOptions = {}): Promise<Receipt> {
  return submit("message.inject", { env, connection }, message, signal);
}

/** Looks again for evidence of a message whose outcome is unknown. It never sends. */
export function recheck(connection: Connection, receipt: Receipt, { env = process.env, signal }: HostOptions = {}): Promise<Receipt> {
  return call("message.recheck", { env, connection, receipt }, { signal });
}

/**
 * Asks a session that the user has open to compact its context, and waits until
 * the harness settles that or the signal aborts, which leaves the outcome
 * unknown. Give the signal a timeout: a session that is closed meanwhile may
 * never settle it. A session that is not idle refuses, so no turn is
 * interrupted; in OpenCode, a turn that starts just after that check runs
 * first, and the compaction follows even when the wait has ended. When to ask
 * is up to the caller: the summary is a model call, which can cost. It rejects
 * only when nothing was asked.
 */
export async function compactIdle(connection: Connection, { env = process.env, signal }: HostOptions = {}): Promise<IdleCompacted> {
  try {
    return await call("message.compactIdle", { env, connection }, { signal });
  } catch (error) {
    if (!(error instanceof Ended)) throw error;
    return { outcome: "unknown", reason: error.message };
  }
}

/**
 * Returns the files of the plugin that `compactIdle` needs in a Claude Code
 * session, by their path in the plugin's directory. The caller installs them.
 */
export function claudeCompactor(): Promise<Record<string, string>> {
  return call("message.claudeCompactor", {});
}

/** Returns the extension that `connect` needs in a Pi session. The caller installs it in Pi's extensions directory. */
export function piReceiver(): Promise<string> {
  return call("message.piReceiver", {});
}

async function submit(method: string, params: object, message: Message, signal?: AbortSignal): Promise<Receipt> {
  const identified = { id: randomUUID(), ...message };
  try {
    return await call(method, { ...params, message: identified }, { signal });
  } catch (error) {
    if (!(error instanceof Ended)) throw error;
    return {
      message_id: identified.id, preference: message.delivery ?? "steer", timing: "unknown",
      submitted: true, submitted_at: new Date().toISOString(), outcome: "unknown", evidence: error.message, wake: { outcome: "not_attempted" },
    };
  }
}

export interface WorkerOptions {
  surface: Surface;
  /** The stdin of the worker, such as that of a `ChildProcess`. */
  stdin: { readonly writable: boolean; write(line: string, done: (error?: Error | null) => void): unknown };
  session_id?: string;
  /** The version of the harness. Without it, no version is checked. */
  version?: string;
  /** What `inject` chooses from, instead of all that the surface supports. */
  capabilities?: Capability[];
}

/** Wraps a running worker. The caller owns the process and passes each line of its stdout to `observe`. */
export async function openWorker({ stdin, ...options }: WorkerOptions): Promise<Worker> {
  return new Worker(await call<number>("worker.open", options), stdin);
}

export type { Worker };

class Worker {
  #id: number;
  #closed?: Error;
  #turns = new Set<Turn>(); // of every inject that has not returned
  #turn?: Turn; // whose line Go asks to write next
  #last = Promise.resolve(); // when the latest turn is over

  constructor(id: number, stdin: WorkerOptions["stdin"]) {
    this.#id = id;
    writers.set(id, async (line: string) => {
      const { id, uuid } = JSON.parse(line);
      const turn = this.#turn?.id === (uuid ?? id) ? this.#turn : undefined;
      if (turn?.stopped) return { failed: "stopped before it was written" };
      if (!stdin.writable) return { failed: "the stdin of the worker is closed" };
      if (turn) turn.begun = true;
      try {
        const error = await new Promise<Error | null | undefined>((done) => stdin.write(line, done));
        return error ? { failed: error.message, begun: true } : {};
      } finally {
        turn?.end();
      }
    });
  }

  /**
   * Writes one message and waits until the output settles its fate or the
   * signal aborts, which leaves the outcome unknown until `recheck`. An ACP
   * worker reports on a message sent during a turn only when the turn that
   * answers it ends.
   * Messages are written in the order of the calls. One whose write has not
   * begun when the signal aborts or the worker closes is never written, and
   * rejects.
   */
  async inject(message: Message, { signal }: CallOptions = {}): Promise<Receipt> {
    signal?.throwIfAborted();
    if (this.#closed) throw this.#closed;
    const turn = new Turn(message.id || randomUUID());
    const abort = () => turn.stop(signal!.reason);
    signal?.addEventListener("abort", abort);
    this.#turns.add(turn);
    try {
      return await Promise.race([turn.refused, this.#submit(turn, message)]);
    } finally {
      signal?.removeEventListener("abort", abort);
      this.#turns.delete(turn);
    }
  }

  async #submit(turn: Turn, message: Message): Promise<Receipt> {
    const earlier = this.#last;
    this.#last = turn.over;
    await earlier;
    try {
      if (turn.stopped) return await turn.refused;
      this.#turn = turn;
      const receipt = await submit("worker.inject", { worker: this.#id }, { ...message, id: turn.id }, turn.canceled.signal);
      if (!turn.begun) throw new Error(receipt.evidence); // Go ended before it asked for the write
      return receipt;
    } finally {
      if (!turn.begun) turn.end();
    }
  }

  /** Returns what the output has said since `inject` left a receipt unknown. It never sends. */
  recheck(receipt: Receipt): Promise<Receipt> {
    return call("worker.recheck", { worker: this.#id, receipt });
  }

  /**
   * Asks the idle worker to compact its saved conversation now and waits until
   * the harness settles the attempt or the signal aborts, which leaves the
   * outcome unknown. It reads the session before and after, and reports what
   * was stored apart from the outcome. The caller owns the worker, its auth,
   * budget, timeout and retries.
   */
  compact(ask: CompactAsk, { signal }: CallOptions = {}): Promise<Compacted> {
    return call("worker.compact", { worker: this.#id, ask }, { signal });
  }

  /** Asks the harness to abandon the compaction that `compact` waits for. It writes nothing when none waits. */
  cancelCompaction({ signal }: CallOptions = {}): Promise<void> {
    return call("worker.compact.cancel", { worker: this.#id }, { signal });
  }

  /** Reads one line of the worker's stdout. */
  observe(line: string): Promise<void> {
    return call("worker.observe", { worker: this.#id, line });
  }

  /**
   * Forgets the worker, whose process the caller still owns. It settles every
   * `inject` or `compact` that waits. A written command can still finish.
   */
  async close(): Promise<void> {
    writers.delete(this.#id);
    this.#closed = new Error("the worker is closed");
    for (const turn of this.#turns) turn.stop(this.#closed);
    await call("worker.close", { worker: this.#id });
  }
}

// Turn is the place of one message in the order of writes. Only this process
// knows whether the write has begun, so it decides what stopping means: before
// that the message is never written, and Go is not told, because its question
// could then arrive in the turn of a later message. After that Go returns the
// receipt it has.
class Turn {
  constructor(readonly id: string) {}

  begun = false;
  stopped = false;
  canceled = new AbortController();
  end!: () => void;
  over = new Promise<void>((resolve) => (this.end = resolve));
  #refuse!: (reason: unknown) => void;
  refused = new Promise<never>((_, reject) => (this.#refuse = reject));

  stop(reason: unknown) {
    if (this.begun) return this.canceled.abort(reason);
    this.stopped = true;
    this.#refuse(reason);
  }
}

/**
 * Asks an idle agent of the Cursor SDK to compact its saved conversation now,
 * from the process that owns the agent. Go reads the session before and after
 * to judge what was stored. If supplied, `ask.model` must match the agent's
 * configured model. `run` is kept for call compatibility. The signal cancels
 * the summary run.
 */
export async function compactCursor<R extends SummaryRun>(
  agent: SummarizingAgent<R>, run: Run | undefined, ask: CompactAsk, { signal }: CallOptions = {},
): Promise<Compacted> {
  if (ask.session.retry) {
    throw new Error("compaction covers the whole session; input exclusion is only available when reading or transferring");
  }
  const model = agent.model?.id;
  if (ask.model && ask.model !== model) {
    throw new Error(`open the Cursor SDK agent with model ${ask.model} before compacting (configured model: ${model || "none"})`);
  }
  const selection = { ...ask.session, id: ask.session.id || agent.agentId, unfinished: true };
  if (selection.store.surface !== "cursor-sdk" || selection.id !== agent.agentId) {
    throw new Error(`the saved session must belong to Cursor SDK agent ${agent.agentId}`);
  }
  signal?.throwIfAborted();
  const asked = async () => {
    const { compact } = await import("./message/cursor.mjs");
    const raw = await compact(agent, run, { signal });
    return {
      ...raw,
      model_selected: model ? `the agent is configured with model ${model}` : "",
    };
  };
  // Go needs the callback to settle before reading the store, even after an abort.
  return call("compact.cursor", { selection }, { asked });
}
