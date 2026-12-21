import { writeFileSync } from "node:fs";
import { createServer } from "node:http";

const [sdk, adapter, action, options] = process.argv.slice(2);
// The SDK also logs to stdout.
const result = await run().catch((error) => ({ error: error.message }));
writeFileSync("../cursor.json", JSON.stringify(result));

async function run() {
  process.env.CURSOR_BACKEND_URL = await silentBackend();
  const { Agent, Cursor } = await import(`${sdk}/dist/esm/index.js`);
  const settings = JSON.parse(options);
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
    request.resume();
    if (request.url.endsWith("/RunSSE")) return response.writeHead(200, { "content-type": "application/connect+proto" }).flushHeaders();
    if (request.url.endsWith("/BidiAppend")) return response.writeHead(200, { "content-type": "application/proto" }).end();
    const answer = answers[request.url];
    response.writeHead(answer ? 200 : 404, { "content-type": "application/json" }).end(JSON.stringify(answer ?? {}));
  });
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(`http://127.0.0.1:${server.address().port}`)));
}
