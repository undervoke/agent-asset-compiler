import { spawn } from "node:child_process";
import { writeFileSync } from "node:fs";
import { createInterface } from "node:readline";
import { bind, guard, serve } from "@undervoke/agent-protocol-kit/hook";
import { openWorker } from "@undervoke/agent-protocol-kit/message";

if (process.argv[2] === "guard") {
  const rules = [{ builtin: "shell", command: "touch *", effect: "deny", reason: "DENIED" }];
  await serve("pi-rpc", guard("pi-rpc", rules));
} else {
  const { content, flag } = await bind("pi-rpc", { name: "npm", command: [process.execPath, import.meta.filename, "guard"], events: ["before_tool"] });
  writeFileSync("../guard.ts", content);
  const child = spawn("pi", ["--mode", "rpc", flag, "../guard.ts"], { stdio: ["pipe", "pipe", "inherit"] });
  const worker = await openWorker({ surface: "pi-rpc", stdin: child.stdin });
  const ended = new Promise((done) => createInterface({ input: child.stdout }).on("line", (line) => {
    worker.observe(line);
    if (JSON.parse(line).type === "agent_end") done();
  }));
  await worker.inject({ kind: "user", text: "OPEN-0" });
  await ended;
  child.stdin.end();
}
