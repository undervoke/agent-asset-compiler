// Uses the npm package as a consumer does: node npm.mjs <case>.
import { spawn } from "node:child_process";
import { writeFileSync } from "node:fs";
import { createInterface } from "node:readline";
import { bind, guard, resolve as hookPath, serve } from "@undervoke/agent-protocol-kit/hook";
import { inject, openWorker, piReceiver, recheck } from "@undervoke/agent-protocol-kit/message";
import { capabilities, connect, current, supports } from "@undervoke/agent-protocol-kit/session";
import { compile, resolve as skillPath } from "@undervoke/agent-protocol-kit/skill";
import { decide, expose, identify, names, permit, resolve as settingPath } from "@undervoke/agent-protocol-kit/tool";

const print = (value) => console.log(JSON.stringify(value));
const rules = [{ builtin: "shell", command: "touch *", effect: "deny", reason: "DENIED" }];

const cases = {
  // A worker whose shell calls the guard case answers.
  async worker() {
    const { content, flag } = await bind("pi-rpc", { name: "npm", command: [process.execPath, import.meta.filename, "guard"], events: ["before_tool"] });
    writeFileSync("../guard.ts", content);
    const child = spawn("pi", ["--mode", "rpc", flag, "../guard.ts"], { stdio: ["pipe", "pipe", "inherit"] });
    const worker = await openWorker({ surface: "pi-rpc", stdin: child.stdin });
    const ended = new Promise((done) => createInterface({ input: child.stdout }).on("line", (line) => {
      worker.observe(line);
      if (JSON.parse(line).type === "agent_end") done();
    }));
    print(await worker.inject({ kind: "user", text: "WORKER-1" }));
    await ended;
    child.stdin.end();
  },
  async guard() {
    const plan = await permit("pi-rpc", rules);
    await serve("pi-rpc", async (event) => {
      const [target] = await identify("pi-rpc", event.tool);
      if (target.builtin === "shell") return guard("pi-rpc", plan.guard)(event);
    });
  },
  async session() {
    const connection = await connect(await connect({ harness: "pi", session_id: process.argv[3] }));
    const receipt = await inject(connection, { kind: "synthetic", text: "SESSION-1" });
    print(await recheck(connection, { ...receipt, outcome: "unknown" }));
  },
  async mapping() {
    const roots = { home: "/h" };
    const call = { name: "bash", id: "1", input: { command: "touch x" } };
    const { files } = await compile("pi", { name: "greet", description: "Greet.", body: "Hello." });
    const { results } = await expose("pi", { hide: [{ builtin: "shell" }] });
    print([
      (await current({ env: { PI_SESSION_ID: "s" } })).session_id, supports(await capabilities("pi"), "inject", "user"), (await piReceiver()) !== "",
      files["SKILL.md"].content, await skillPath("pi", "user", "greet", roots),
      await names("pi", results[0]), (await identify("pi", call))[0].command, (await decide("pi", rules, call)).reason, results[0].hidden,
      await settingPath("codex-desktop", "user", "settings", "x", roots), await hookPath("pi", "user", "x", roots),
    ]);
  },
};
await cases[process.argv[2]]();
