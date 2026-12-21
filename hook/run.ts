type Binding = { name: string; command: string[]; events: string[]; tools?: string[]; seconds: number; fail_closed?: boolean };
type Reply = { decision?: "deny" | "ask" | "approve"; reason?: string; context?: string; continue?: string };

const bound = (event: string, tool?: string) =>
  binding.events.includes(event) && (!tool || !binding.tools?.length || binding.tools.includes(tool));

// ask runs the bound command with one event in the directory of the session. A
// command that fails leaves the event unanswered, except that a fail-closed
// binding denies a tool call. warn shows the user what it wrote to stderr.
async function ask(event: { event: string } & Record<string, unknown>, directory: string, warn: (text: string) => void): Promise<Reply> {
  try {
    return await new Promise<Reply>((resolve, reject) => {
      const child = spawn(binding.command[0], binding.command.slice(1), {
        cwd: directory, timeout: binding.seconds * 1000,
      });
      let output = "", problem = "";
      child.stdout.setEncoding("utf8").on("data", chunk => { output += chunk; });
      child.stderr.setEncoding("utf8").on("data", chunk => { problem += chunk; });
      child.stdin.on("error", () => {});
      child.on("error", reject);
      child.on("close", code => {
        problem = problem.trim();
        if (code !== 0) return reject(new Error(problem || `exited with ${code}`));
        if (problem) warn(`${binding.name}: ${problem}`);
        try { resolve(JSON.parse(output)); } catch (error) { reject(error); }
      });
      child.stdin.end(JSON.stringify(event));
    });
  } catch (error) {
    warn(`${binding.name}: hook failed: ${(error as Error).message}`);
    if (binding.fail_closed && event.event === "before_tool") return { decision: "deny", reason: `${binding.name} hook failed` };
    return {};
  }
}
