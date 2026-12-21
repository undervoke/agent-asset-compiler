import { createRequire } from "node:module";
import { dirname, join } from "node:path";

// executable finds the command in the optional dependency for this machine,
// the only one of them that npm installs.
export function executable(): string {
  const name = `@undervoke/agent-protocol-kit-${process.platform}-${process.arch}`;
  let manifest;
  try {
    manifest = createRequire(import.meta.url).resolve(`${name}/package.json`);
  } catch (cause) {
    throw new Error(`${name} is not installed`, { cause });
  }
  return join(dirname(manifest), process.platform === "win32" ? "agent-protocol-kit.exe" : "agent-protocol-kit");
}
