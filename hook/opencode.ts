import { spawn } from "node:child_process";
import { resolve } from "node:path";

// A plain object satisfies the plugin contract without resolving
// "@opencode/plugin" from the plugin directory.
export default {
  id: binding.name,
  async setup(ctx: any) {
    // One server runs the sessions of many directories, its own is another.
    const { directory } = ctx.location;
    const answer = (event: string, sessionID: string, more: object) =>
      ask({ event, harness: "opencode", session_id: sessionID, cwd: directory, ...more }, directory, console.warn);
    const called = (call: any) =>
      ({ tool: { name: call.tool, id: call.id, input: call.input }, cwd: resolve(directory, String(call.input?.workdir ?? "")) });

    if (bound("before_tool")) {
      // Permission is evaluated later, during the call, and names it only by ID.
      const effects = new Map<string, "allow" | "ask">();
      await ctx.tool.hook("execute.before", async (call: any) => {
        if (!bound("before_tool", call.tool)) return;
        const reply = await answer("before_tool", call.sessionID, called(call));
        if (reply.decision === "deny") throw new Error(reply.reason || `denied by ${binding.name}`);
        if (reply.decision) effects.set(call.id, reply.decision === "ask" ? "ask" : "allow");
      });
      await ctx.permission.hook("evaluate", (request: any) => {
        const effect = request.source?.type === "tool" && effects.get(request.source.id);
        if (effect) request.effect = effect;
      });
      await ctx.tool.hook("execute.after", (call: any) => { effects.delete(call.id); });
    }

    if (bound("after_tool")) await ctx.tool.hook("execute.after", async (call: any) => {
      if (!bound("after_tool", call.tool)) return;
      const failed = call.status === "error";
      const reply = await answer("after_tool", call.sessionID, { ...called(call), result: failed ? call.error : call.result, failed });
      if (!reply.context) return;
      if (failed) call.error = { ...call.error, message: `${call.error.message}\n\n${reply.context}` };
      else call.result = { ...call.result, content: [...(call.result.content ?? []), { type: "text", text: reply.context }] };
    });

    // OpenCode has no session-start hook, so the first model request of a
    // session in this process stands in for it.
    if (bound("session_start")) {
      const started = new Map<string, Promise<Reply>>();
      await ctx.session.hook("context", async (request: any) => {
        let start = started.get(request.sessionID);
        // An answer from before this process means the session was resumed.
        const resumed = request.messages.some((message: any) => message.role === "assistant");
        if (!start) started.set(request.sessionID, start = answer("session_start", request.sessionID, { resumed }));
        const { context } = await start;
        // The hook changes one request, not the history, so each repeats it.
        if (context) request.system.push({ type: "text", text: context });
      });
    }

    if (bound("stop")) {
      const continued = new Set<string>();
      await ctx.session.hook("experimental.idle", async (idle: any) => {
        const reply = await answer("stop", idle.sessionID, { continued: continued.delete(idle.sessionID) });
        if (!reply.continue) return;
        continued.add(idle.sessionID);
        await ctx.session.synthetic({ sessionID: idle.sessionID, text: reply.continue, description: binding.name });
      });
    }
  },
};
