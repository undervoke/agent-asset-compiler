/** Names tools the same way on every harness, and converts what to hide, show, allow, ask about or deny. */
import { call } from "./rpc.js";
import type { Surface } from "./session.js";
import type { Roots, Scope } from "./skill.js";

/** A built-in tool, or the tools of an MCP server. */
export type Target =
  | {
      /**
       * A common name, such as `shell` or `web_search`. In a rule of `permit`,
       * `*` stands for the calls no other rule covers.
       */
      builtin: string;
      /**
       * Narrows `shell` to commands. In a rule it is a pattern for one simple
       * command, where `*` matches any text and a final ` *` that is the only
       * one also matches the command without arguments.
       */
      command?: string;
      server?: never;
      tool?: never;
    }
  | {
      server: string;
      /** Missing means every tool of the server. */
      tool?: string;
      builtin?: never;
      command?: never;
    };

export interface Server {
  name: string;
  /** The name the harness registers it under, when that differs. */
  as?: string;
  /** What the server offers. A harness that hides tools one by one needs it to show just a few. */
  tools?: string[];
}

/** A tool call as a hook or an event stream reports it. */
export interface Call {
  name: string;
  input?: unknown;
}

/** `deny` wins over `ask`, and `ask` over `allow`. */
export type Rule = Target & {
  effect: "allow" | "ask" | "deny";
  /** Shown to the agent with a denial where the harness can. */
  reason?: string;
};

/** A rule of `Plan.guard`. `allowed` and `asked` mark what the harness decides about, so that a hook leaves it alone. */
export type GuardRule = Target & { effect: Rule["effect"] | "allowed" | "asked"; reason?: string };

/**
 * What the model may discover. Showing narrows only the group it names: shown
 * built-ins hide the other built-ins, and shown tools of a server its others.
 */
export interface Exposure {
  show?: Target[];
  hide?: Target[];
  /** Limits the ways to the tools of a server that stay visible. */
  reach?: Access[];
}

/**
 * A way the model gets to an MCP tool: `declared` puts its definition in every
 * request, `searched` leaves the definition for the model to look up, and
 * `scripted` lets a program of the model call it, in codemode of Pi, execute of
 * OpenCode or exec of Codex.
 */
export type Path = "declared" | "searched" | "scripted";

/** Asks to leave only these paths to the tools of a server open. */
export type Access = Target & { paths: Path[] };

/** A value for a file or object the caller owns. A list adds to the list already there unless `replace` is set, and any other value replaces it. */
export interface Setting {
  /** A file that `resolve` locates, or the options object of the Cursor SDK. */
  file: "settings" | "mcp" | "rules" | "agent_options";
  /** Missing means the whole file. */
  key?: string[];
  value: unknown;
  replace?: boolean;
}

/** How a surface can honor the requests. */
export interface Plan {
  settings?: Setting[];
  /** Options to launch a worker with. */
  args?: string[];
  /** What only a hook can do: bind a command that answers with `guard` of `hook` and these rules, which need no servers. */
  guard?: GuardRule[];
  results: Result[];
  /** Only in a plan of `configure`. */
  servers?: ServerPlan[];
}

/** What a plan guarantees about a server as a whole. */
export interface ServerPlan {
  server: string;
  /** As requested. */
  start?: "enabled" | "disabled";
  /** The key that `start` is written to. Missing means that nothing is written for it, and `limits` tells why. */
  mechanism?: string;
  /** The harness neither launches the server nor connects to it by itself, whether `start` or a hide sees to that. */
  launch_prevented: boolean;
  /** The model finds none of its tools. */
  tools_hidden: boolean;
  /** A hide of the request uses the key that turns the server on, so that whoever enables it undoes the hide too. */
  enabling_unhides: boolean;
  /** How the user enables the server in the app of the harness. */
  switch: Switch;
  needs?: string[];
  limits?: string[];
}

export interface Switch {
  /** `unknown` when nobody has tried it. */
  support: "native" | "unsupported" | "unknown";
  /**
   * Where the change goes: `entry` for the entry of the server, where
   * `readToggle` finds it, `project` for a list the harness keeps for one
   * project, or `service` for one directory until its service restarts.
   */
  scope?: "entry" | "project" | "service";
  verified_version?: string;
  note?: string;
}

/** What the entry of a server says. It is what is saved, not whether the server runs. */
export interface Toggle {
  /**
   * `unset` when the entry says neither, which harnesses take for enabled,
   * `unsupported` when the harness reads no such key in that scope, and
   * `invalid` when the entry is missing or no object, or its key no
   * boolean.
   */
  state: "enabled" | "disabled" | "unset" | "unsupported" | "invalid";
  /** The key of the entry that decides. */
  key?: string;
  /** False for a disabled server that the harness starts all the same, and only hides the tools of. */
  launch_prevented: boolean;
}

export type Result = Target & {
  effect: Rule["effect"] | "show" | "hide" | "reach";
  reason?: string;
  /** What makes the harness honor the request. Missing means nothing does, and `limits` tells why. */
  mechanism?: string;
  /** The model cannot discover the target. */
  hidden: boolean;
  /** A call to the target is refused. */
  blocked: boolean;
  /** Conditions the caller has to meet. */
  needs?: string[];
  /** What stays without guarantee. */
  limits?: string[];
  /**
   * What a rule of `permit` comes to by how the session is launched, or a
   * stricter one of the request that covers all of its target. `under` picks
   * the one for a launch.
   */
  resolutions?: Resolution[];
  /** The paths that stay open for a `reach` by how the session is launched. `through` picks those for a launch. */
  reached?: Reached[];
};

/**
 * What a session is launched with that decides about calls, such as
 * `{ approval_policy: "never" }`. tool/conditions.tsv has the names and values.
 * A name that is left out can have any value, also where the harness has a
 * default. The `agentMode` "" of Antigravity CLI is a value.
 */
export type Condition = Record<string, string>;

/** What a rule comes to under a condition. A sandbox can still stop a call that runs. */
export interface Resolution {
  /** The values that lead to the outcome. Missing means any launch. */
  when?: Record<string, string[]>;
  /**
   * `prompt` waits for the person at the terminal or the host of a worker,
   * `review` leaves the decision to a model of the harness, `run` asks nobody.
   */
  outcome: "prompt" | "review" | "run" | "reject" | "unknown";
  /** The version a call was made on. Missing for what only documentation says. */
  verified_version?: string;
  /** What an unknown outcome depends on. */
  needs?: string[];
  note?: string;
}

/** The paths that stay open under a condition. */
export interface Reached {
  /** The values that lead to these paths. Missing means any launch. */
  when?: Record<string, string[]>;
  /** Empty means the model does not find the tool. Null when `needs` tells what they depend on. */
  paths: Path[] | null;
  /** The version the paths were tried on. */
  verified_version?: string;
  needs?: string[];
  note?: string;
}

/** Returns the names under which calls to the target reach a hook. Empty when the surface has no such tool, or a server needs `tools`. */
export function names(surface: Surface, target: Target, servers?: Server[]): Promise<string[]> {
  return call("tool.names", { surface, target, servers });
}

/** Returns the targets a call may be: several when the harness gives them one name, none when the tool is unknown. */
export function identify(surface: Surface, toolCall: Call, servers?: Server[]): Promise<Target[]> {
  return call("tool.identify", { surface, call: toolCall, servers });
}

/** Returns the strictest rule that covers a call, or null. */
export function decide(surface: Surface, rules: GuardRule[], toolCall: Call, servers?: Server[]): Promise<Rule | null> {
  return call("tool.decide", { surface, rules, call: toolCall, servers });
}

export function expose(surface: Surface, exposure: Exposure, servers?: Server[]): Promise<Plan> {
  return call("tool.expose", { surface, exposure, servers });
}

/**
 * Is `expose` that also plans which servers the harness starts with a session,
 * by name: a disabled one stays registered but is neither launched nor connected
 * to. A server that `start` leaves out keeps its key. A hide wins over
 * `enabled`, and `reach` counts once a server that is off is on again.
 * `Plan.servers` reports each server that `start` names or that is hidden as a
 * whole.
 */
export function configure(surface: Surface, exposure: Exposure, start: Record<string, "enabled" | "disabled">, servers?: Server[]): Promise<Plan> {
  return call("tool.configure", { surface, exposure, start, servers });
}

/** Reads the entry of one server, as parsed from the file of a scope that `resolve` locates. */
export function readToggle(surface: Surface, scope: Scope, entry: unknown): Promise<Toggle> {
  return call("tool.readToggle", { surface, scope, entry });
}

export function permit(surface: Surface, rules: Rule[], servers?: Server[]): Promise<Plan> {
  return call("tool.permit", { surface, rules, servers });
}

/**
 * Returns what a rule comes to in a session launched under the condition. It is
 * unknown when the condition leaves out something whose values do not all lead
 * to the same outcome, or has a value nobody checked.
 */
export function under(result: Result, condition: Condition): Promise<Resolution> {
  return call("tool.under", { result, condition });
}

/**
 * Returns the paths that stay open in a session launched under the condition,
 * whose names and values are in tool/access.tsv.
 */
export function through(result: Result, condition: Condition): Promise<Reached> {
  return call("tool.through", { result, condition });
}

/** Returns the path of a `Setting.file`. The name is that of a rules file. */
export function resolve(surface: Surface, scope: Scope, file: Exclude<Setting["file"], "agent_options">, name: string, roots: Roots): Promise<string> {
  return call("tool.resolve", { surface, scope, file, name, roots });
}
