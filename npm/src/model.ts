/** Asks which models a harness offers and where it compacts by itself, and converts targets for that threshold. */
import { call, type CallOptions } from "./rpc.js";
import type { Environment, Surface } from "./session.js";
import type { Condition, Setting } from "./tool.js";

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
   * about ten requests for each to its provider to tell. The others tell every
   * window without a request, except Grok Build, which tells none.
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

/** One model on the launch described by `list`. */
export interface CompactionQuery extends Omit<Query, "windows"> {
  /** The ID and, for Pi, the context window from `list`. */
  model: Pick<Model, "id" | "context_window">;
  /** Let APK start Claude Code, which contacts the user's provider. It sends no prompt and counts no tokens. */
  allow_provider?: boolean;
}

/**
 * Where a fresh session starts to compact by itself without a target from
 * `compactAt`, in the same tokens as `Compaction.starts`. Returns null when
 * unknown, including when automatic compaction is off.
 *
 * Pi starts one offline process. Extensions named in `args` still run.
 * Claude Code starts one process only with `allow_provider`. A large first
 * turn can raise its threshold. It is unknown with a percentage override, and
 * after about 5 seconds for a model on its default window without a lower one
 * ahead, such as claude-opus-4-6: that may be an answer from too early.
 * Other harnesses return null without starting a process.
 */
export function compactionStart(surface: Surface, query: CompactionQuery): Promise<number | null> {
  const { model: { id, context_window }, dir = process.cwd(), env = process.env, args, allow_provider, signal } = query;
  return call("model.compactionStart", { surface, model: { id, context_window }, dir, env, args, allow_provider }, { signal });
}

/** What a target applies to. */
export interface Scope {
  /** One start of the harness, instead of a setting that stays. */
  launch: boolean;
  /** The `id` of one model, or "" for every model. */
  model: string;
}

/** Where a harness should start to compact by itself. */
export interface Target {
  /**
   * How full the context should be then. It is no limit: a tool result or a
   * prompt can take the context far beyond it before the harness checks. What
   * the harness keeps beside the summary counts again, so a low target is
   * either missed or met anew with every request.
   */
  tokens: number;
  scope?: Partial<Scope>;
  /** The `context_window` of the model, if the caller knows it. */
  window?: number;
}

/**
 * When a harness compares the context with the target: before each request to
 * the model, also between the tool calls of a turn, or when a turn ended.
 */
export type Checkpoint = "before_request" | "after_turn";

/** How a surface can meet a target. */
export interface Compaction {
  settings?: Setting[];
  /** Options to launch with. */
  args?: string[];
  /** Variables to launch with. */
  env?: Record<string, string>;
  /**
   * What the values above apply to: that of the target, or one launch where a
   * surface has no setting that stays.
   */
  scope: Scope;
  /**
   * The number of tokens where compaction starts with them, by what the last
   * answer reports, cached tokens and output included, and the estimate of the
   * harness for what came after it. It differs from the target where the
   * harness limits it, and is 0 where nothing can meet the target. Without
   * `window` it holds for a window that is large enough.
   */
  starts: number;
  checks?: Checkpoint[];
  /** Conditions the caller has to meet. */
  needs?: string[];
  /** What stays without guarantee. */
  limits?: string[];
}

/** Converts a target. It writes and starts nothing. */
export function compactAt(surface: Surface, target: Target): Promise<Compaction> {
  return call("model.compactAt", { surface, target });
}
