/** Injects input into agent sessions and reports what is known about its acceptance. */
import { randomUUID } from "node:crypto";
import { call, Ended, writers, type CallOptions } from "./rpc.js";
import type { Capability, Connection, HostOptions, Surface } from "./session.js";

/** Whom the agent sees as the author: the user, or input marked as not typed by the user. */
export type Kind = "user" | "synthetic";

/** Orders the timings: `steer`, the default, prefers the running turn, and `queue` avoids interrupting it. */
export type Preference = "steer" | "queue";

export interface Message {
  /** A UUID that identifies the message in receipts. Generated when missing. */
  id?: string;
  kind: Kind;
  text: string;
  delivery?: Preference;
}

/** What is known about one message. It is plain data, which a caller can store for `recheck`. */
export interface Receipt {
  message_id: string;
  /** The ID of the message inside the harness, when it has one. */
  native_id?: string;
  kind: Kind;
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

/** Rejects a message before it is sent: the surface cannot deliver its kind. */
export interface UnsupportedKindError extends Error {
  code: "unsupported_kind";
  surface: Surface;
  kind: Kind;
  supported: Kind[];
}

/** Rejects a message before it is sent: the session has no open route. */
export interface NotConnectableError extends Error {
  code: "not_connectable";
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
      message_id: identified.id, kind: message.kind, preference: message.delivery ?? "steer", timing: "unknown",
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
  #written = Promise.resolve();
  #wrote = () => {};

  constructor(id: number, stdin: WorkerOptions["stdin"]) {
    this.#id = id;
    writers.set(id, async (line: string) => {
      this.#wrote();
      if (!stdin.writable) return { failed: "the stdin of the worker is closed" };
      const error = await new Promise<Error | null | undefined>((done) => stdin.write(line, done));
      return error ? { failed: error.message, begun: true } : {};
    });
  }

  /**
   * Writes one message and waits until the output settles its fate or the
   * signal aborts, which leaves the outcome unknown until `recheck`. An ACP
   * worker reports on a message sent during a turn only when that turn ends.
   * Messages are written in the order of the calls.
   */
  async inject(message: Message, { signal }: CallOptions = {}): Promise<Receipt> {
    const earlier = this.#written;
    let wrote = () => {};
    this.#written = new Promise((resolve) => (wrote = resolve));
    await earlier;
    this.#wrote = wrote;
    try {
      return await submit("worker.inject", { worker: this.#id }, message, signal);
    } finally {
      wrote();
    }
  }

  /** Returns what the output has said since `inject` left a receipt unknown. It never sends. */
  recheck(receipt: Receipt): Promise<Receipt> {
    return call("worker.recheck", { worker: this.#id, receipt });
  }

  /** Reads one line of the worker's stdout. */
  observe(line: string): Promise<void> {
    return call("worker.observe", { worker: this.#id, line });
  }

  /** Forgets the worker. The caller still owns its process. */
  async close(): Promise<void> {
    writers.delete(this.#id);
    await call("worker.close", { worker: this.#id });
  }
}
