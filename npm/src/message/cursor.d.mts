import type { Message, Receipt } from "../message.js";

/** The parts of a `Run` of `@cursor/sdk` that the adapter uses. */
export interface Run {
  readonly id: string;
  readonly status: string;
  wait(): Promise<unknown>;
  cancel(): Promise<void>;
  steer?(text: string): Promise<unknown>;
}

/** The parts of an `SDKAgent` of `@cursor/sdk` that the adapter uses. */
export interface Agent<R extends Run, Options> {
  send(text: string, options?: Options): Promise<R>;
}

/**
 * Delivers one message to an agent of the Cursor SDK from the process that
 * owns it. `run` is the agent's latest run, or undefined before the first. It
 * rejects only before anything is sent, and settles once the SDK tells what
 * became of the message, which can take until a running run ends. `next` is
 * the run that the message starts, if it does.
 */
export function inject<R extends Run, Options>(
  agent: Agent<R, Options>, run: R | undefined, message: Omit<Message, "kind"> & { kind?: Message["kind"] }, options?: Options,
): Promise<{ receipt: Receipt; next?: R }>;

/** The parts of a summary run of `@cursor/sdk` that the adapter uses. */
export interface SummaryRun extends Run {
  stream(): AsyncIterable<{ type: string; status?: string; fallback?: boolean }>;
}

/** The parts of an `SDKAgent` of `@cursor/sdk` that `compact` uses. */
export interface SummarizingAgent<R extends SummaryRun> {
  readonly agentId: string;
  readonly model?: { id: string };
  summarize(): Promise<R>;
}

/** What the adapter reports of one summary run, before the store is compared. */
export interface CursorCompacted {
  outcome: "completed" | "nothing_to_compact" | "failed" | "cancelled" | "unknown";
  reason: string;
  /** The SDK trimmed the transcript instead of letting a model summarize it. */
  fallback?: boolean;
}

/**
 * Asks an agent of the Cursor SDK to summarize its conversation now, from the
 * process that owns it. `run` is the agent's latest run, or undefined. It
 * waits for a running run to end, then settles once the summary run ends.
 * `signal` cancels the summary run. It throws only for an agent that is busy
 * with a run the caller started itself.
 */
export function compact<R extends SummaryRun>(
  agent: SummarizingAgent<R>, run: Run | undefined, options?: { signal?: AbortSignal },
): Promise<CursorCompacted>;
