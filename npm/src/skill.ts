/** Compiles a portable skill into documents relative to its skill directory. */
import { call } from "./rpc.js";
import type { Harness } from "./session.js";

/** A Markdown body with its build-time metadata. */
export interface Source {
  name: string;
  description: string;
  body: string;
  invocation_name?: string;
  invocation_policy?: "explicit-only" | "model-eligible";
  /** Invocation names by skill ID. */
  invokes?: Record<string, string>;
  resources?: Resource[];
  /** Lines appended to the Resource Binding section. */
  resource_binding?: string;
  /** Servers for `{MCP_CALL}`, by name. */
  mcp?: Record<string, { description: string; /** Call names by logical tool, then by target. */ tools: Record<string, Record<string, string>> }>;
  /** The GOOS of the install machine; only `windows` changes the output. */
  os?: string;
  claude?: {
    when_to_use?: string;
    argument_hint?: string;
    arguments?: string[];
    user_invocable?: boolean;
    disallowed_tools?: string[];
  };
  codex?: { short_description?: string; default_prompt?: string };
}

/** A companion file the caller ships relative to `SKILL.md`. */
export interface Resource {
  id: string;
  path: string;
  executable?: boolean;
  /** A native executable, which Windows names with `.exe`. */
  binary?: boolean;
}

/** A generated document has `content`; otherwise `resource` names the `Resource` whose bytes the caller supplies. */
export interface File {
  content?: string;
  resource?: string;
  executable?: boolean;
}

export interface Result {
  /** `SKILL.md` up to its body, for a caller that wraps the body in markers of its own. */
  preamble: string;
  body: string;
  /** The skill directory by relative path. */
  files: Record<string, File>;
}

export type Scope = "user" | "project";

/** Locations on the install machine. A missing override falls back to its default under `home`. */
export interface Roots {
  home?: string;
  project?: string;
  xdg_config_home?: string;
  codex_home?: string;
  pi_coding_agent_dir?: string;
  claude_config_dir?: string;
  grok_home?: string;
  hermes_home?: string;
}

export function compile(target: Harness, source: Source): Promise<Result> {
  return call("skill.compile", { target, source });
}

/** Returns the native directory of the skill with this ID. */
export function resolve(target: Harness, scope: Scope, id: string, roots: Roots): Promise<string> {
  return call("skill.resolve", { target, scope, id, roots });
}
