import { writeFileSync, readFileSync, appendFileSync } from "node:fs";
import { createServer } from "node:http";
import { createHash } from "node:crypto";
import { join, resolve } from "node:path";

// What the SDK sent to the backend for a run. The frames are in hexadecimal.
let sent = "";

const [sdk, adapter, action, options] = process.argv.slice(2);

async function run() {
  const settings = JSON.parse(options);
  process.env.CURSOR_BACKEND_URL = await localBackend(action === "compact" ? summaryResponses(settings.agent) : undefined);
  const { Agent, Cursor, JsonlLocalAgentStore } = await import(`${sdk}/dist/esm/index.js`);
  if (action === "compact") {
    settings.local.store = new JsonlLocalAgentStore("../store");
    const agent = await Agent.resume(settings.agent, { model: { id: "offline" }, local: settings.local });
    const { compactCursor } = await import("@undervoke/agent-protocol-kit/message");
    const ask = { session: { store: { surface: "cursor-sdk", dir: resolve("../store") }, id: agent.agentId }, model: "offline" };
    const first = await compactCursor(agent, undefined, ask);
    if (!first.transfer_ready) throw new Error(`first compaction lost context: ${JSON.stringify(first)}`);
    return { compact: await compactCursor(agent, undefined, ask) };
  }
  if (action === "resume") {
    settings.local.store = new JsonlLocalAgentStore("../store");
    const agent = await Agent.resume(settings.agent, { model: { id: "offline" }, local: settings.local });
    const shown = JSON.stringify(await Agent.messages.list(settings.agent, { runtime: "local", ...settings.local }));
    const next = await agent.send("NEXT-1");
    for (let waited = 0; !sent && waited < 200; waited++) await new Promise((done) => setTimeout(done, 50));
    await next.cancel();
    await next.wait();
    const frames = sent.match(/(?:[0-9a-f]{2}){20,}/g) ?? [];
    return { agent: agent.agentId, shown, sent: Buffer.from(frames.join(""), "hex").toString("base64") };
  }
  if (action === "catalog") {
    const { fromCursor } = await import("@undervoke/agent-protocol-kit/model");
    const [model] = await fromCursor(await Cursor.models.list());
    settings.model = { id: model.id };
  }
  const agent = await Agent.create({ model: { id: "offline" }, ...settings });
  if (action !== "inject") return { agent: agent.agentId, model: settings.model?.id };
  const { inject } = await import(adapter);
  const { receipt, next } = await inject(agent, undefined, { kind: "user", text: "OPEN-0" });
  await next.cancel();
  await next.wait();
  return { agent: agent.agentId, receipt, run: next.id };
}

// localBackend answers only on loopback. Runs stay open until cancelled unless
// a scenario supplies the run stream.
function localBackend(respondToRun = (response) => response.flushHeaders()) {
  const answers = {
    "/v1/models": { items: [{ id: "offline", displayName: "offline" }] },
    // An unsigned token that never expires.
    "/auth/exchange_user_api_key": { accessToken: "e30.eyJleHAiOjk5OTk5OTk5OTl9.x", refreshToken: "x" },
  };
  const server = createServer((request, response) => {
    request.setEncoding("latin1").on("data", (part) => { if (request.url.endsWith("/BidiAppend")) sent += part; });
    if (request.url.endsWith("/RunSSE")) {
      response.writeHead(200, { "content-type": "application/connect+proto" });
      return respondToRun(response);
    }
    if (request.url.endsWith("/BidiAppend")) return response.writeHead(200, { "content-type": "application/proto" }).end();
    const answer = answers[request.url];
    response.writeHead(answer ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(answer ?? {}));
  });
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(`http://127.0.0.1:${server.address().port}`)));
}

// The second response replaces the first summary reference on the stored
// checkpoint, as the service can do instead of appending another reference.
function summaryResponses(agentId) {
  let previous;
  return (response) => {
    const text = previous ? "SECOND-SUMMARY" : "FIRST-SUMMARY";
    const summaryBlob = str(1, text); // ConversationSummary{summary}
    const blobId = createHash("sha256").update(summaryBlob).digest();
    const reference = bytes(6, blobId);
    let checkpoint = checkpointWithSummary(agentId, blobId, summaryBlob, reference, previous);
    if (previous) checkpoint = Buffer.concat([checkpoint, bytes(1, Buffer.alloc(32, 17))]);
    previous = reference;
    response.end(Buffer.concat([
      summaryStarted(), summaryText(text), envelope(bytes(3, checkpoint)),
      summaryCompleted(), turnEnded(), endStream(),
    ]));
  };
}

function checkpointWithSummary(agentId, blobId, summaryBlob, reference, previous) {
  const rows = (file) => readFileSync(join("../store", file), "utf8").trim().split("\n").map((l) => JSON.parse(l));
  const agent = rows("agents.ndjson").findLast((a) => a.agentId === agentId);
  const root = agent.latestCheckpoint.rootBlobId;
  const blob = rows("checkpoints.ndjson").find((b) => b.agentId === agentId && b.blobId === root);
  const state = Buffer.from(blob.dataBase64, "base64");
  const at = previous ? state.lastIndexOf(previous) : state.length;
  if (at < 0) throw new Error("the first summary reference was not saved");
  appendFileSync("../store/checkpoints.ndjson", JSON.stringify({
    agentId, blobId: blobId.toString("hex"), dataBase64: summaryBlob.toString("base64"),
  }) + "\n");
  return Buffer.concat([state.subarray(0, at), reference, state.subarray(at + (previous?.length ?? 0))]);
}

// protobuf helpers for the connect+proto frames of a summary run.
const tag = (field, wire) => (field << 3) | wire;
const len = (n) => {
  const out = [];
  do { let b = n & 0x7f; n >>>= 7; if (n) b |= 0x80; out.push(b); } while (n);
  return Buffer.from(out);
};
const bytes = (field, payload) => Buffer.concat([Buffer.from([tag(field, 2)]), len(payload.length), payload]);
const str = (field, text) => bytes(field, Buffer.from(text));
const varint = (field, n) => Buffer.concat([Buffer.from([tag(field, 0)]), len(n)]);
const envelope = (payload, flags = 0) => Buffer.concat([Buffer.from([flags]), Buffer.from([(payload.length >>> 24) & 255, (payload.length >>> 16) & 255, (payload.length >>> 8) & 255, payload.length & 255]), payload]);
// AgentServerMessage{interaction_update: InteractionUpdate{...}}
const update = (oneofField, payload) => envelope(bytes(1, bytes(oneofField, payload)));
const summaryStarted = () => update(10, Buffer.alloc(0));
const summaryText = (text) => update(9, str(1, text));
const summaryCompleted = () => update(11, Buffer.alloc(0));
const turnEnded = () => update(14, Buffer.concat([varint(1, 1), varint(2, 1)]));
const endStream = () => envelope(Buffer.from("{}"), 2);
// The SDK also logs to stdout. The invocation stays after the helpers it uses.
const result = await run().catch((error) => ({ error: error.message }));
writeFileSync("../cursor.json", JSON.stringify(result));
