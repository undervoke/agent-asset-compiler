import { spawn } from "node:child_process";
import { once } from "node:events";
import { writeFileSync } from "node:fs";
import { createInterface } from "node:readline";
import { bind, guard, serve } from "@undervoke/agent-protocol-kit/hook";
import { openWorker } from "@undervoke/agent-protocol-kit/message";
import { list, mark, read, store, transfer } from "@undervoke/agent-protocol-kit/session";

if (process.argv[2] === "guard") {
  const rules = [{ builtin: "shell", command: "touch *", effect: "deny", reason: "DENIED" }];
  await serve("pi-rpc", guard("pi-rpc", rules));
} else {
  await run(process.argv[2] === "compact");
}

async function run(compacting) {
  const args = ["--mode", "rpc"];
  if (!compacting) {
    const { content, flag } = await bind("pi-rpc", { name: "npm", command: [process.execPath, import.meta.filename, "guard"], events: ["before_tool"] });
    writeFileSync("../guard.ts", content);
    args.push(flag, "../guard.ts");
  }
  const child = spawn("pi", args, { stdio: ["pipe", "pipe", "inherit"] });
  const closed = once(child, "close");
  const worker = await openWorker({ surface: "pi-rpc", stdin: child.stdin });
  try {
    const ended = new Promise((done) => createInterface({ input: child.stdout }).on("line", (line) => {
      const observed = worker.observe(line);
      if (JSON.parse(line).type === "agent_end") done(observed);
    }));
    await worker.inject({ kind: "user", text: "OPEN-0" });
    await ended;

    const pi = await store("pi-rpc");
    const [{ session_id: id }] = await list(pi, { limit: 1 });
    if (compacting) await compactAndCancel(worker, { store: pi, id });
    else await transferSession(pi, id);
  } finally {
    child.stdin.end();
    await closed;
    await worker.close();
  }
}

async function compactAndCancel(worker, session) {
  const requested = createInterface({ input: process.stdin });
  const seen = requested[Symbol.asyncIterator]().next();
  const running = worker.compact({ session });
  if ((await seen).done) throw new Error("the fake model did not receive a summary request");
  requested.close();
  await worker.cancelCompaction();
  const got = await running;
  const saved = await read({ ...session, unfinished: true });
  const original = saved.context.records.some((r) => r.parts?.some((p) => p.text === "OPEN-0"));
  if (got.outcome !== "cancelled" || got.transfer_ready || saved.compactions.length || !original) {
    throw new Error(JSON.stringify({ got, saved }));
  }
}

async function transferSession(pi, id) {
  const before = await mark(pi, id);
  const from = { store: pi, id, unfinished: true, retry: { before, text: "NOT SENT" } };
  const { context, retry } = await read(from);
  const { outcome, session } = await transfer(from, { store: pi, cwd: process.cwd() });
  const copy = await read({ store: pi, path: session?.path });
  if (retry.outcome !== "not_stored" || outcome !== "created" || !context.records.length || copy.session_id === id || copy.context.records[0].parts[0].text !== "OPEN-0")
    throw new Error(JSON.stringify({ retry, outcome, session, copy }));
}
