/** Lets one command answer the lifecycle events of every harness. */
import { text } from "node:stream/consumers";
import { call } from "./rpc.js";
import type { Identity, Surface } from "./session.js";
import type { Roots, Scope } from "./skill.js";
import type { Call, GuardRule, Server } from "./tool.js";

export type Name = "before_tool" | "after_tool" | "session_start" | "stop";

/** One command and the events it answers. */
export interface Binding {
  /** Identifies the owner among other hooks. */
  name: string;
  /**
   * The argv of a program that calls `serve`. It starts in the directory of the
   * session, except on Antigravity, on Grok Build, which starts it in the root of
   * the repository, on Hermes Agent, which starts it where its gateway was started,
   * and for a user hook of Cursor.
   */
  command: string[];
  events: Name[];
  /** Native tool names; none means every tool. */
  tools?: string[];
  /** The time limit, 60 by default. */
  seconds?: number;
  /** Denies the tool call when the command itself fails. Without it the call passes. */
  fail_closed?: boolean;
}

/** A file that makes the harness run the command. */
export interface Registration {
  /** JSON or TypeScript. An installer merges the JSON for Hermes Agent into the YAML of its `config.yaml`. */
  content: string;
  /** The file also holds entries of others, so an installer merges `content` into it. */
  shared: boolean;
  /** Loads the file into a worker launched with `<flag> <path>`, without installing it. */
  flag?: string;
}

export interface Event extends Identity {
  event: Name;
  /** Where the session works, or where a shell call starts. Missing on Hermes Agent, which does not tell. */
  cwd?: string;
  /** Set for `before_tool` and `after_tool`. */
  tool?: Call & { id?: string };
  /** Marks a `before_tool` that answers the harness's own permission request. */
  permission?: boolean;
  /** The tool's output as the harness reports it. */
  result?: unknown;
  failed?: boolean;
  /** Missing where the surface cannot tell a resumed session. */
  resumed?: boolean;
  /** Marks a `stop` that follows an earlier continuation, so a hook can avoid continuing forever. */
  continued?: boolean;
}

/** What a hook answers. An empty reply changes nothing. */
export interface Reply {
  /** `ask` requests a permission decision, and `approve` grants the one the harness would ask for, on OpenCode and Codex also what the user's own rules ask about. */
  decision?: "deny" | "ask" | "approve";
  /** Shown to the agent with a denial, or with a request. */
  reason?: string;
  /** Added after a tool's result, or at the start of a session. */
  context?: string;
  /** Keeps a stopping turn running with this input. */
  continue?: string;
}

/** Rejects a registration or reply that the surface cannot honor. */
export interface UnsupportedError extends Error {
  code: "unsupported";
  surface: Surface;
  protocol: Name | "hook_binding";
  feature: string;
}

/** Converts the binding to the registration format of the surface. */
export function bind(surface: Surface, binding: Binding): Promise<Registration> {
  return call("hook.bind", { surface, binding });
}

/** Returns where the harness reads the registration. */
export function resolve(surface: Surface, scope: Scope, name: string, roots: Roots): Promise<string> {
  return call("hook.resolve", { surface, scope, name, roots });
}

/** Whether a harness runs an installed hook for one event. */
export interface Readiness {
  event: Name;
  /** `unknown` never means that the hook will not run. */
  state: "ready" | "not_ready" | "unknown";
  /** What keeps the hook from running, what is not known, or what a ready state rests on. */
  reason?: string;
}

/**
 * Reports whether a session that starts in `cwd` runs a binding that was
 * installed for a scope, or without one, a binding loaded with
 * `Registration.flag`. It grants no trust. It reads what the harness saved, so
 * it cannot see trust given for one session only, launch options that leave
 * hooks out, or a policy an administrator set elsewhere than in a file.
 */
export function check(surface: Surface, scope: Scope | undefined, binding: Binding, roots: Roots, cwd: string): Promise<Readiness[]> {
  return call("hook.check", { surface, scope, binding, roots, cwd });
}

/**
 * Answers one hook invocation: reads the event from stdin and writes the reply
 * to stdout. When it rejects it wrote nothing, and the command should exit
 * non-zero, which the harness treats as a failed hook.
 */
export async function serve(surface: Surface, handle: (event: Event) => Reply | void | Promise<Reply | void>): Promise<void> {
  const asked = async (event: Event) => (await handle(event)) ?? {};
  const output = await call<string>("hook.serve", { surface, input: await text(process.stdin) }, { asked });
  await new Promise((written) => process.stdout.write(output, written));
}

/** Answers `before_tool` from permission rules, such as the `guard` of a `Plan`. A call no rule covers passes. */
export function guard(surface: Surface, rules: GuardRule[], servers?: Server[]): (event: Event) => Promise<Reply> {
  return (event) => call("hook.guard", { surface, rules, servers, event });
}
