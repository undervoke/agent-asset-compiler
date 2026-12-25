# agent-protocol-kit

One API for talking to every coding agent, as a Go module and an npm package. When an agent changes its protocol, only this repository has to change.

This is a personal project: it covers what my own tools need, and the API may change without notice.

| Package | What it does |
|---|---|
| `session` | Identifies the current session, finds those that processes have open, connects to one, and lists, reads and transfers saved ones |
| `message` | Sends a message into a session, wakes it when idle, and compacts a worker's saved conversation or an open session that is idle |
| `skill` | Compiles one skill for each agent and finds where to install it |
| `hook` | Runs one command on tool, session start and stop events |
| `tool` | Names tools the same way everywhere and hides, allows, asks about or denies them, and sets which MCP servers start with a session |
| `model` | Lists the models an agent offers, with their context windows and effort values, and reports or sets where it compacts by itself |

## Supported agents

An agent behaves differently depending on where it runs, so support is per surface.

| Agent | Session the user opened | Worker a program started |
|---|---|---|
| Claude Code | CLI | stream-json |
| Codex | Desktop app on macOS | |
| OpenCode v2 | Any client of its background service | |
| Antigravity | CLI (`agy`) | `agy acp` |
| Pi | CLI | RPC |
| Cursor | | SDK |
| Grok Build | CLI | `grok agent stdio` |
| Hermes Agent | Any client of its gateway | |

Other surfaces, such as the Antigravity and Cursor IDEs, may read the same skill and hook files, but nothing is verified there.

[session/support.tsv](session/support.tsv) lists each feature with its limits and the version it was verified on.

## Usage

```go
import (
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

conn, err := session.Host{}.Connect(ctx, session.Identity{Harness: "claude-code", ID: id})
if err != nil {
	return err
}
receipt, err := message.Inject(ctx, conn, message.Message{Text: "The build finished."})
```

Saved sessions need no running agent. This copies what a session still has in context into a new one that a worker can resume:

```go
store, err := session.Host{}.Store(session.OpenCode)
if err != nil {
	return err
}
made, err := session.Transfer(ctx, session.Selection{Store: store, ID: id},
	session.Destination{Store: session.Store{Surface: session.PiRPC, Dir: workerSessions}, CWD: project})
```

`made` tells whether a session was created, what it lacks, and what is unverified.

The npm package, `@undervoke/agent-protocol-kit`, has the same functions but is not published yet.

## License

[MIT](LICENSE)
