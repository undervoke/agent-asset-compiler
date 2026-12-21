// Runs one agent of the Cursor SDK: node cursor_worker.mjs <sdk> <adapter>
// <agent options>. Each input line is a message for the adapter or
// {"cancel":true}. Without CURSOR_BACKEND_URL it talks to Cursor.
import { createServer } from "node:http";
import { createInterface } from "node:readline";

const [sdk, adapter, options] = process.argv.slice(2);
if (process.env.CURSOR_BACKEND_URL === "offline") process.env.CURSOR_BACKEND_URL = await silentBackend();
const { Agent } = await import(`${sdk}/dist/esm/index.js`);
const { inject } = await import(adapter);
const print = (value) => console.log(JSON.stringify(value));

const agent = await Agent.create(JSON.parse(options)).catch((error) => {
  print({ refused: error.message });
  process.exit();
});
print({ agent: agent.agentId });
let run;
for await (const line of createInterface({ input: process.stdin })) {
  const message = JSON.parse(line);
  if (message.cancel) await run.cancel();
  else inject(agent, run, message).then(report, (error) => print({ refused: error.message }));
}

function report({ receipt, next }) {
  if (next) {
    run = next;
    next.wait().then(({ result }) => print({ ended: next.id, result }));
  }
  print({ receipt });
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
