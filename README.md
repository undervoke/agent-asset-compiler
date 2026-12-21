# agent-protocol-kit

A Go module and npm package that reach every coding agent through the same contracts, and own what differs between them. When a harness changes its protocol, only this repository changes.

| Package | Contract |
|---|---|
| `session` | Identify the current session, find the route into one, and report what its surface supports |
| `message` | Inject a message, wake an idle session, and report what is known about acceptance |
| `skill` | Compile a portable skill and resolve where it is installed |
| `hook` | Bind one command to tool, session start and stop events, and answer them |
| `tool` | Name tools the same way everywhere, and convert what to hide, show, allow, ask about or deny |

Callers own policy: rule lists and priorities, installing and removing files, ownership of user settings, retries, and workflows. An API that cannot honor a request says so before acting, or lists the limit in its result.

## Support

[session/support.tsv](session/support.tsv) is what `Capabilities` returns for the five interactive surfaces and four workers.

- `native` uses the harness's own feature and `adapter` adds logic to it. `unknown` is never chosen.
- `min_version` is the oldest version with evidence of the feature. Empty means none was established, not that every version works.
- `verified_version` is the version whose live case passed. Empty means none has, as for the whole Cursor SDK, whose live case has never run.
- Codex cases drive the CLI and App Server inside the Desktop app, not its window, which waking a thread would open.

Three files run inside a harness, so the caller installs them: `message.PiReceiver` as a Pi extension that `Connect` needs, `message.CursorInjector` as a module of the process that owns a Cursor agent, and the plugin or extension `hook.Bind` returns for OpenCode and Pi.

```sh
go test -tags compat ./compat -count=1
```

runs every case against the installed harnesses and tmux, each with its own home and a local fake model. The cases of the npm package are skipped without `npm ci` in `npm`. The Cursor SDK takes no local model, so its cases are skipped without these variables:

- `APK_CURSOR_SDK`, the directory of an installed `@cursor/sdk`, runs the offline cases. They show that the adapter fits the SDK, not what a model sees, so they never set `verified_version`.
- `APK_CURSOR_LIVE`, a model ID, and `CURSOR_API_KEY` also run the live case, which makes paid calls.

No hook runs these cases, so run them after a harness update and before a release. The hooks that `lefthook install` sets up need `npm ci` in `npm`; they vet and type-check a commit, and build the npm package for every platform before a push.

## Example

```go
c, err := session.Host{}.Connect(ctx, session.Identity{Harness: "claude-code", ID: id})
receipt, err := message.Inject(ctx, c, message.Message{Kind: message.Synthetic, Text: "The build finished."})

plan, err := tool.Permit(session.Codex, []tool.Rule{{Target: tool.Target{Builtin: "shell", Command: "git push *"}, Effect: tool.Deny}}, nil)
// Merge plan.Settings and pass plan.Args. If plan.Guard has rules, bind a command that runs:
err = hook.Serve(session.Codex, os.Stdin, os.Stdout, hook.Guard(session.Codex, plan.Guard, nil))
```

## TypeScript and JavaScript

`@undervoke/agent-protocol-kit` has the same functions under `/session`, `/message`, `/skill`, `/hook` and `/tool`. Fields keep the names of the JSON tags, and `error.code` tells the error types apart. It is not published yet; this builds it and the package per platform that carries the Go command it runs:

```sh
npm ci --prefix npm
node npm/pack.mjs <version> <out-dir>
```

```ts
import { connect } from "@undervoke/agent-protocol-kit/session";
import { inject } from "@undervoke/agent-protocol-kit/message";

const connection = await connect({ harness: "claude-code", session_id: id });
const receipt = await inject(connection, { kind: "synthetic", text: "The build finished." });
```

The Cursor adapter is `/message/cursor`; it takes the agent that the caller created, so the package never loads the SDK. The types in `npm/src` are written by hand: change them together with the Go ones.

## Skills

`skill` is a pure mapping: it owns the native `SKILL.md` and Codex `agents/openai.yaml` format, the per-file layout of the skill directory, and each host's skill directory convention. For example, `{ASK_TOOL}` becomes `AskUserQuestion` in Claude Code and `question` in OpenCode. Callers own reading sources, policy text, resource bytes and builds, environment values, writing files and permissions, collisions with existing installs, and versioning.

Host policy is caller text: prepend sections such as tool availability guidance to `body`, and pass lines for the Resource Binding section, such as Codex network escalation, in `resource_binding`.

### Host mappings

What differs between hosts is data in [skill/contracts.tsv](skill/contracts.tsv), [skill/capabilities.tsv](skill/capabilities.tsv), and [skill/bindings.tsv](skill/bindings.tsv). The Go code keeps the shared formats and the algorithm behind each binding `type`.

- A binding applies only when its contract is listed and its host's support is `native` (the host's own name or field) or `extension` (from an extension package the caller installs). `unknown` marks a contract the compiler does not map on that host.
- A `frontmatter` or `openai` binding with an `input` writes its `value` when the source value equals it; one without passes the source value through.
- Row order matters per host: keys keep the order rows first write them within each section, the first row to write a key wins, and the first `path` row whose root is set wins.
- The tables are rectangular and use standard quoting; write an empty last cell as `""` because editors drop trailing tabs.

### CLI

```sh
go build -o agent-protocol-kit .
./agent-protocol-kit -target codex < source.json
./agent-protocol-kit -target codex -scope user -home "$HOME" -codex-home "$CODEX_HOME" < source.json
```

stdin is one source object; unknown fields and trailing data are errors. `name`, `description`, and `body` are required; the optional fields are the JSON tags in [skill/source.go](skill/source.go).

```json
{"name": "greet", "description": "Greet the user.", "body": "Ask the user's name with {ASK_TOOL}.\n"}
```

stdout maps each path relative to the skill directory to generated `content`, or to the `resource` ID whose bytes the caller supplies, marked `executable` when it must run. `-scope` adds the resolved `dir`:

```json
{"dir":"/Users/me/.codex/skills/greet","files":{"SKILL.md":{"content":"---\nname: greet\ndescription: \"Greet the user.\"\n---\n\nAsk the user's name with request_user_input or request_user_input_async.\n"},"agents/openai.yaml":{"content":"interface:\n  display_name: \"greet\"\n"}}}
```

### Library

```go
result, err := skill.Compile("codex", skill.Source{Name: "greet", Description: "Greet the user.", Body: body})
if err != nil {
	return err
}
files := result.Files() // result.Preamble and result.Body are also available separately
dir, err := skill.Resolve("codex", skill.User, "greet", skill.Roots{Home: home, CodexHome: os.Getenv("CODEX_HOME")})
```

Built for personal use. Licensed under the [MIT License](LICENSE).
