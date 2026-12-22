import { writeFileSync } from "node:fs";
import { createServer } from "node:http";

// What the SDK sent to the backend for a run. The frames are in hexadecimal.
let sent = "";

const [sdk, adapter, action, options] = process.argv.slice(2);
// The SDK also logs to stdout.
const result = await run().catch((error) => ({ error: error.message }));
writeFileSync("../cursor.json", JSON.stringify(result));

async function run() {
  process.env.CURSOR_BACKEND_URL = await silentBackend();
  const { Agent, Cursor, JsonlLocalAgentStore } = await import(`${sdk}/dist/esm/index.js`);
  const settings = JSON.parse(options);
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

// silentBackend answers what the SDK asks before a run and never the run
// itself, so no model is involved and a run lasts until it is cancelled.
function silentBackend() {
  const answers = {
    "/v1/models": { items: [{ id: "offline", displayName: "offline" }] },
    // An unsigned token that never expires.
    "/auth/exchange_user_api_key": { accessToken: "e30.eyJleHAiOjk5OTk5OTk5OTl9.x", refreshToken: "x" },
  };
  const server = createServer((request, response) => {
    request.setEncoding("latin1").on("data", (part) => { if (request.url.endsWith("/BidiAppend")) sent += part; });
    if (request.url.endsWith("/RunSSE")) return response.writeHead(200, { "content-type": "application/connect+proto" }).flushHeaders();
    if (request.url.endsWith("/BidiAppend")) return response.writeHead(200, { "content-type": "application/proto" }).end();
    const answer = answers[request.url];
    response.writeHead(answer ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(answer ?? {}));
  });
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(`http://127.0.0.1:${server.address().port}`)));
}
