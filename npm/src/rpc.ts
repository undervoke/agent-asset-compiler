// Runs the Go module, so that both libraries share one implementation: the
// first call starts its command, which internal/rpc makes answer every later
// one. The process ends with this one and does not keep it alive.
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";
import { executable } from "./binary.js";

export interface CallOptions {
  signal?: AbortSignal;
}

// Asked answers a question that a call puts to its caller.
type Asked = (question: any) => unknown;

interface Call {
  resolve(result: any): void;
  reject(error: unknown): void;
  asked?: Asked;
}

interface Frame {
  id: number;
  to?: number;
  params?: unknown;
  result?: unknown;
  error?: { message: string; details?: object };
}

interface Process {
  calls: Map<number, Call>;
  send(frame: object): void;
  hold(alive: boolean): void;
}

// Ended rejects the calls that were running when the process ended, so what
// they did is unknown.
export class Ended extends Error {}

// writers answer for the stdin of open workers, by the ID that worker.open
// returned.
export const writers = new Map<number, Asked>();

let running: Process | undefined;
let last = 0;

export async function call<T>(method: string, params: object, { signal, asked }: CallOptions & { asked?: Asked } = {}): Promise<T> {
  signal?.throwIfAborted();
  const { calls, send, hold } = (running ??= start());
  const id = ++last;
  // The call still answers with what it knows by then.
  const cancel = () => send({ id: 0, method: "cancel", params: { id } });
  signal?.addEventListener("abort", cancel);
  try {
    return await new Promise<T>((resolve, reject) => {
      calls.set(id, { resolve, reject, asked });
      hold(true);
      send({ id, method, params });
    });
  } catch (error) {
    if ((error as { code?: string }).code === "aborted") signal?.throwIfAborted();
    throw error;
  } finally {
    signal?.removeEventListener("abort", cancel);
    calls.delete(id);
    if (calls.size === 0) hold(false);
  }
}

function start(): Process {
  const child = spawn(executable(), ["serve"], { stdio: ["pipe", "pipe", "inherit"], windowsHide: true });
  const calls = new Map<number, Call>();
  const send = (frame: object) => void child.stdin.write(JSON.stringify(frame) + "\n");
  const started: Process = { calls, send, hold };
  const end = (error: Error) => {
    if (running === started) running = undefined;
    for (const call of calls.values()) call.reject(error);
  };
  child.on("error", end); // it did not start
  child.on("close", (code, signal) => end(new Ended(`agent-protocol-kit ended with ${signal ?? code}`)));
  child.stdin.on("error", () => {}); // close follows
  createInterface({ input: child.stdout }).on("line", (line) => receive(JSON.parse(line)));
  let held = true;
  return started;

  function hold(alive: boolean) {
    // Bun never lets go of a pipe that ref() was called on needlessly.
    if (alive === held) return;
    held = alive;
    // The declared types of the pipes leave out that they are sockets.
    for (const handle of [child, child.stdin, child.stdout] as Partial<NodeJS.RefCounted>[]) {
      alive ? handle.ref?.() : handle.unref?.();
    }
  }

  function receive({ id, to, params, result, error }: Frame) {
    if (to) return void answer(id, to, params);
    const call = calls.get(id);
    error ? call?.reject(Object.assign(new Error(error.message), error.details)) : call?.resolve(result);
  }

  async function answer(id: number, to: number, question: unknown) {
    const call = calls.get(to);
    try {
      send({ id, result: await (call?.asked ?? writers.get(to))!(question) });
    } catch (error) {
      call?.reject(error); // with its stack, which the process would drop
      send({ id, error: { message: String(error) } });
    }
  }
}
