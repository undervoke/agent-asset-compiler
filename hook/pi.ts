import { spawn } from "node:child_process";
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

export default function (pi: ExtensionAPI) {
  let context: string | undefined;
  let continued = false;
  const answer = (event: string, ctx: ExtensionContext, more: object) =>
    ask({ event, harness: "pi", session_id: ctx.sessionManager.getSessionId(), cwd: ctx.cwd, ...more }, ctx.cwd,
      // Writing to the terminal would break the screen.
      text => { ctx.hasUI ? ctx.ui.notify(text, "warning") : console.warn(text); });

  if (bound("before_tool")) pi.on("tool_call", async (call, ctx) => {
    if (!bound("before_tool", call.toolName)) return;
    const reply = await answer("before_tool", ctx, { tool: { name: call.toolName, id: call.toolCallId, input: call.input } });
    if (reply.decision === "deny") return { block: true, reason: reply.reason };
    // Pi has no permissions, so the adapter asks. Print mode has nobody to answer.
    if (reply.decision === "ask" && !(ctx.hasUI && await ctx.ui.confirm(`Allow ${call.toolName}?`, `${JSON.stringify(call.input)}\n${reply.reason ?? ""}`)))
      return { block: true, reason: "The user did not approve this call" };
  });

  if (bound("after_tool")) pi.on("tool_result", async (result, ctx) => {
    if (!bound("after_tool", result.toolName)) return;
    const reply = await answer("after_tool", ctx, {
      tool: { name: result.toolName, id: result.toolCallId, input: result.input }, result: result.content, failed: result.isError,
    });
    // Replacing content drops structuredContent unless it is returned too.
    if (reply.context) return {
      content: [...result.content, { type: "text", text: reply.context }], structuredContent: result.structuredContent,
    };
  });

  if (bound("session_start")) {
    pi.on("session_start", async (start, ctx) => {
      const resumed = start.reason === "resume" || start.reason === "fork" || start.reason === "reload" ||
        ctx.sessionManager.getEntries().some(entry => entry.type === "message");
      context = (await answer("session_start", ctx, { resumed })).context;
    });
    // session_start cannot add input, so the first run carries it.
    pi.on("before_agent_start", () => {
      if (!context) return;
      const content = context;
      context = undefined;
      return { message: { customType: binding.name, content, display: false } };
    });
  }

  if (bound("stop")) {
    pi.on("agent_before_settle", async (settle, ctx) => {
      const reply = await answer("stop", ctx, { continued });
      if (!reply.continue) return;
      continued = true;
      return { entries: [...settle.entries, { type: "custom_message", customType: binding.name, content: reply.continue, display: true }], continue: true };
    });
    pi.on("agent_settled", () => { continued = false; });
  }
}
