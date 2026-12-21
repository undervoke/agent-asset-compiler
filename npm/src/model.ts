/** Asks the harnesses which models they offer. */
import { call, type CallOptions } from "./rpc.js";
import type { Environment, Surface } from "./session.js";
import type { Condition } from "./tool.js";

/** A model a harness offers. What the harness does not tell is left out, which never stands for "none", "off" or a default. */
export interface Model {
  /** What the harness takes as a model: `provider/model` for OpenCode and Pi. */
  id: string;
  name?: string;
  /**
   * What the harness takes for the window, in tokens, before a setting narrows
   * it. Claude Code and Pi also have a number for a model they do not know. See
   * `windows` of the query for Claude Code.
   */
  context_window?: number;
  /**
   * The values the harness takes for this model, by its own names. Empty means
   * that the model takes none, and null that the harness does not tell. On
   * OpenCode they are the variants of the model.
   */
  efforts: string[] | null;
  /** The one of the model itself, which a setting can replace. */
  default_effort?: string;
  /** What the model decides about the paths to MCP tools, for `through`. Only Codex Desktop leaves that to the model. */
  condition?: Condition;
  /** What decides a name that is not in `condition`. */
  needs?: string[];
}

/** The launch to ask for, because its settings and sign-in decide what a harness offers. */
export interface Query extends CallOptions {
  /** Where the session would start, instead of the current directory. */
  dir?: string;
  /** Its environment, instead of that of this process. */
  env?: Environment;
  /** Its options. */
  args?: string[];
  /**
   * The IDs of the models whose window is wanted on Claude Code, which sends
   * about ten requests for each to its provider to tell. The others tell the
   * window of every model without a request.
   */
  windows?: string[];
}

/**
 * Starts a process of the harness, asks it, and ends it. No session and no
 * setting changes, but the process keeps its logs and caches where the harness
 * has them. It runs no hooks of Claude Code, unless `args` has `--settings` of
 * its own. It does run the extensions of Pi and the plugins of OpenCode, which
 * can add models; `--no-extensions` leaves out those of Pi.
 */
export function list(surface: Exclude<Surface, "cursor-sdk">, { dir = process.cwd(), env = process.env, args, windows, signal }: Query = {}): Promise<Model[]> {
  return call("model.list", { surface, dir, env, args, windows }, { signal });
}

/**
 * Reads what `Cursor.models.list()` returned. A model can have several windows
 * there; the one of its default variant counts.
 */
export function fromCursor(listed: readonly object[]): Promise<Model[]> {
  return call("model.fromCursor", { listed });
}
