type Binding = { name: string; command: string[]; events: string[]; tools?: string[]; seconds: number; fail_closed?: boolean };
type Reply = { decision?: "deny" | "ask" | "approve"; reason?: string; context?: string; continue?: string };

const bound = (event: string, tool?: string) =>
  binding.events.includes(event) && (!tool || !binding.tools?.length || binding.tools.includes(tool));

// ask runs the bound command with one event. A command that fails leaves the
// event unanswered, except that a fail-closed binding denies a tool call.
async function ask(event: { event: string } & Record<string, unknown>): Promise<Reply> {
  try {
    return await new Promise<Reply>((resolve, reject) => {
      const child = spawn(binding.command[0], binding.command.slice(1), {
        stdio: ["pipe", "pipe", "inherit"], timeout: binding.seconds * 1000,
      });
      let output = "";
      child.stdout.setEncoding("utf8").on("data", chunk => { output += chunk; });
      child.stdin.on("error", () => {});
      child.on("error", reject);
      child.on("close", code => {
        if (code !== 0) return reject(new Error(`exited with ${code}`));
        try { resolve(JSON.parse(output)); } catch (error) { reject(error); }
      });
      child.stdin.end(JSON.stringify(event));
    });
  } catch (error) {
    console.error(`${binding.name}: hook failed:`, error);
    if (binding.fail_closed && event.event === "before_tool") return { decision: "deny", reason: `${binding.name} hook failed` };
    return {};
  }
}
