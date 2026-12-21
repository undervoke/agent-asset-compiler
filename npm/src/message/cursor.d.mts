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
