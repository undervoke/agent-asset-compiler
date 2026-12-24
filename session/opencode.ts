// Records which session this OpenCode terminal shows, where session.Host.Running
// looks for it. It has to run in the terminal's own process: the background
// service runs the sessions, and the server plugins, of every terminal.
import { mkdirSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { createEffect } from "solid-js";

export default {
  id: "agent-protocol-kit.presence",
  setup(context: any) {
    const directory = join(process.env.XDG_STATE_HOME || join(homedir(), ".local/state"), "opencode", "apk", "terminals");
    const record = join(directory, process.pid + ".json");
    const leave = () => rmSync(record, { force: true });
    const report = (step: () => void) => {
      try {
        step();
      } catch (error) {
        context.ui.toast.show({ title: "agent-protocol-kit", message: String(error), variant: "error" });
      }
    };
    createEffect(() => {
      const route = context.ui.router.current();
      report(() => {
        if (route.type !== "session") return leave();
        try {
          mkdirSync(directory, { recursive: true, mode: 0o700 });
          writeFileSync(record + ".new", JSON.stringify({ session: route.sessionID }), { mode: 0o600 });
          renameSync(record + ".new", record);
        } catch (error) {
          // The record still names the session before this one.
          leave();
          throw error;
        }
      });
    });
    return () => report(leave);
  },
};
