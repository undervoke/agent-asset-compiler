// Builds the npm packages, after npm ci in this directory:
//   node npm/pack.mjs <version> <out-dir> [<platform>-<arch>...]
// The main package holds the TypeScript library, and one package per platform
// the command that it runs.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";

const GOOS = { darwin: "darwin", linux: "linux", win32: "windows" };
const GOARCH = { arm64: "arm64", x64: "amd64" };

const [version, out, ...chosen] = process.argv.slice(2);
if (!version || !out) {
  console.error("usage: node npm/pack.mjs <version> <out-dir> [<platform>-<arch>...]");
  process.exit(2);
}
const platforms = chosen.length ? chosen : ["darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64", "win32-x64"];
const repo = resolve(import.meta.dirname, "..");
const { private: _, devDependencies, ...manifest } = JSON.parse(readFileSync(join(repo, "npm/package.json"), "utf8"));
const { license, repository } = manifest;

function writePackage(dir, contents) {
  writeFileSync(join(dir, "package.json"), `${JSON.stringify(contents, null, 2)}\n`);
  copyFileSync(join(repo, "LICENSE"), join(dir, "LICENSE"));
}

function buildPlatform(platform) {
  const [os, cpu] = platform.split("-");
  const dir = resolve(out, `agent-protocol-kit-${platform}`);
  execFileSync("go", ["build", "-trimpath", "-ldflags", "-s -w", "-o", `${dir}/`, "."], {
    cwd: repo, stdio: "inherit", env: { ...process.env, CGO_ENABLED: "0", GOOS: GOOS[os], GOARCH: GOARCH[cpu] },
  });
  const name = `${manifest.name}-${platform}`;
  writePackage(dir, { name, version, description: `The ${platform} command for ${manifest.name}`, license, repository, os: [os], cpu: [cpu] });
  return [name, version];
}

const optionalDependencies = Object.fromEntries(platforms.map(buildPlatform));
const main = resolve(out, "agent-protocol-kit");
mkdirSync(join(main, "message"), { recursive: true });
execFileSync(process.execPath, [join(repo, "npm/node_modules/typescript/bin/tsc"), "-p", join(repo, "npm"), "--outDir", main], { stdio: "inherit" });
copyFileSync(join(repo, "message/cursor.mjs"), join(main, "message/cursor.mjs"));
copyFileSync(join(repo, "npm/src/message/cursor.d.mts"), join(main, "message/cursor.d.mts"));
copyFileSync(join(repo, "README.md"), join(main, "README.md"));
writePackage(main, { ...manifest, version, optionalDependencies });
