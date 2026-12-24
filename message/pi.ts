// Receives messages for the running Pi session over a private unix socket and
// registers that socket where session.Connect looks for it. Install it as a Pi
// extension; Pi offers no route into a session without one.
import { createHash } from "node:crypto";
import { chmodSync, mkdirSync, mkdtempSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { getAgentDir, VERSION } from "@earendil-works/pi-coding-agent";
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

type Request = { id: string; text: string; deliverAs: "steer" | "followUp"; query?: boolean; compact?: boolean };

export default function (pi: ExtensionAPI) {
  // Accepted IDs make a repeated request harmless and answer a later query.
  const accepted = new Set<string>();
  let close = () => {};

  function handle(request: Request) {
    if (request.query) return { accepted: accepted.has(request.id) };
    if (!accepted.has(request.id)) {
      // deliverAs applies while a run is active; an idle session starts one.
      pi.sendMessage({ customType: "apk-message", content: request.text, display: true, details: { id: request.id } },
        { deliverAs: request.deliverAs, triggerTurn: true });
      accepted.add(request.id);
    }
    return { accepted: true };
  }

  function compact(ctx: ExtensionContext, reply: (answer: object) => void) {
    // Pi aborts a running turn to compact.
    if (!ctx.isIdle()) return reply({ compact: "refused" });
    ctx.compact({
      onComplete: () => reply({ compact: "completed" }),
      onError: error => reply({ compact: "failed", error: error.message }),
    });
  }

  pi.on("session_start", (_event, ctx) => {
    close();
    const session = ctx.sessionManager.getSessionId();
    const directory = mkdtempSync(join(tmpdir(), "apk-"));
    const socket = join(directory, createHash("sha256").update(session).digest("hex").slice(0, 8));
    const registrations = join(getAgentDir(), "apk", "sessions");
    // Two processes can have the same session open.
    const registration = join(registrations, `${session}.${process.pid}.json`);
    const server: Server = createServer(connection => {
      let input = "";
      connection.setEncoding("utf8");
      connection.on("error", () => {});
      connection.on("data", chunk => {
        input += chunk;
        const end = input.indexOf("\n");
        if (end < 0) return;
        const reply = (answer: object) => connection.end(JSON.stringify(answer) + "\n");
        try {
          const request: Request = JSON.parse(input.slice(0, end));
          if (request.compact) compact(ctx, reply);
          else reply(handle(request));
        } catch (error) {
          reply({ accepted: false, error: error instanceof Error ? error.message : String(error) });
        }
      });
    });
    close = () => {
      server.close();
      rmSync(registration, { force: true });
      rmSync(directory, { recursive: true, force: true });
      close = () => {};
    };
    server.unref();
    server.listen(socket, () => {
      chmodSync(socket, 0o600);
      mkdirSync(registrations, { recursive: true, mode: 0o700 });
      writeFileSync(registration + ".new", JSON.stringify({ session, socket, version: VERSION, pid: process.pid }), { mode: 0o600 });
      renameSync(registration + ".new", registration);
    });
  });
  pi.on("session_shutdown", () => close());
}
