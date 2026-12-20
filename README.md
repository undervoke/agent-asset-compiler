# agent-protocol-kit

A build-time compiler that turns one portable skill into the native skill directory of each coding agent. For example, `{ASK_TOOL}` becomes `AskUserQuestion` in Claude Code and `question` in OpenCode.

It is a pure mapping: it owns the native `SKILL.md` and Codex `agents/openai.yaml` format, the per-file layout of the skill directory, and each host's skill directory convention. Callers own reading sources, policy text, resource bytes and builds, environment values, writing files and permissions, collisions with existing installs, and versioning.

Host policy is caller text: prepend sections such as tool availability guidance to `body`, and pass lines for the Resource Binding section, such as Codex network escalation, in `resource_binding`.

## Host mappings

What differs between hosts is data in [skill/contracts.tsv](skill/contracts.tsv), [skill/capabilities.tsv](skill/capabilities.tsv), and [skill/bindings.tsv](skill/bindings.tsv). The Go code keeps the shared formats and the algorithm behind each binding `type`.

- A binding applies only when its contract is listed and its host's support is `native` (the host's own name or field) or `extension` (from an extension package the caller installs). `unknown` marks a contract the compiler does not map on that host.
- A `frontmatter` or `openai` binding with an `input` writes its `value` when the source value equals it; one without passes the source value through.
- Row order matters per host: keys keep the order rows first write them within each section, the first row to write a key wins, and the first `path` row whose root is set wins.
- The tables are rectangular and use standard quoting; write an empty last cell as `""` because editors drop trailing tabs.

## CLI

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

## Library

```go
result, err := skill.Compile("codex", skill.Source{Name: "greet", Description: "Greet the user.", Body: body})
if err != nil {
	return err
}
files := result.Files() // result.Preamble and result.Body are also available separately
dir, err := skill.Resolve("codex", skill.User, "greet", skill.Roots{Home: home, CodexHome: os.Getenv("CODEX_HOME")})
```

Built for personal use. Licensed under the [MIT License](LICENSE).
