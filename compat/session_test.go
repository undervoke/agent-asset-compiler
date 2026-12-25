//go:build compat

package compat

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// identify is a tool of the agent that asks which session runs it.
func identify(dir string, _ session.Surface) error {
	id, err := session.Host{}.Current()
	if err != nil {
		return err
	}
	content, err := json.Marshal(id)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "identity.json"), content, 0o600)
}

// A changed session variable or route can leave an accepted message in the
// wrong session. Have the recipient identify itself. Retire a round trip
// when the harness loses Current or interactive Inject.
func (r *rig) identifyWith(call func(string) reply) reply {
	return call(os.Args[0] + " identify " + r.home)
}

func (r *rig) recipient() session.Identity {
	r.t.Helper()
	var id session.Identity
	if err := readJSON(filepath.Join(r.home, "identity.json"), &id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rig) deliver(id session.Identity, request int) {
	r.t.Helper()
	c := r.connect(id)
	receipt, err := message.Inject(context.Background(), c, message.Message{Text: "SESSION-1"})
	if err != nil || !receipt.Submitted || receipt.Outcome != message.Accepted || receipt.Wake.Outcome != message.WakeImplicit {
		r.t.Fatalf("receipt: %+v %v", receipt, err)
	}
	if !r.m.has(request, "SESSION-1") {
		r.t.Fatal("the injected message did not reach the model")
	}
	r.m.call(request + 1)
	if got := r.recipient(); got != id {
		r.t.Fatalf("sent to %+v, received by %+v", id, got)
	}
	if c.Capabilities.Supports("conversation_history", "records") {
		r.stores(c, "SESSION-1")
	}
}

func (r *rig) open(surface session.Surface) []session.Process {
	list := r.host().Running(r.t.Context())
	return list[slices.IndexFunc(list, func(s session.Running) bool { return s.Surface == surface })].Processes
}

// A harness that changes how it registers its processes leaves the session out
// of the list, which reads as if none were open. Delete with Host.Running.
func (r *rig) lists(surface session.Surface, id session.Identity) {
	r.t.Helper()
	r.wait("the process to be listed with its session", func() bool {
		open := r.open(surface)
		return len(open) == 1 && open[0].Identity == id && open[0].PID == r.pane && !open[0].Started.IsZero()
	})
}

// A harness that renames what it tells of a session can make one that waits for
// approval read as idle, so that nobody answers it. Delete each caller when its
// harness loses identity status.
func (r *rig) reaches(surface session.Surface, status session.Status) {
	r.t.Helper()
	r.wait("the session to be "+string(status), func() bool {
		return slices.ContainsFunc(r.open(surface), func(p session.Process) bool { return p.Status == status })
	})
}

func TestClaudeInteractiveSession(t *testing.T) {
	r := claudeRig(t)
	r.m.script = []reply{r.identifyWith(claudeTool)}
	id := session.Identity{Harness: "claude-code", ID: "6f1f1a52-0000-4000-8000-000000000001"}
	r.terminal("claude", "--session-id", id.ID)
	r.deliver(id, 0)
	r.lists(session.ClaudeCode, id)
}

func TestClaudeStatus(t *testing.T) {
	r := claudeRig(t)
	r.writeJSON(".claude/settings.json", map[string]any{"permissions": map[string]any{"defaultMode": "default"}})
	r.m.script = []reply{claudeTool("touch running; until [ -e go ]; do sleep 0.1; done")}
	id := session.Identity{Harness: "claude-code", ID: "6f1f1a52-0000-4000-8000-000000000013"}
	r.terminal("claude", "--session-id", id.ID)
	// A new home shows a dialog before the first turn, which nobody has to answer.
	r.reaches(session.ClaudeCode, session.Idle)
	r.send(id, "OPEN-0")
	r.reaches(session.ClaudeCode, session.Waiting)
	r.tmux("send-keys", "Enter")
	r.reaches(session.ClaudeCode, session.Working)
	r.write("work/go", "")
	r.reaches(session.ClaudeCode, session.Idle)
}

func TestPiInteractiveSession(t *testing.T) {
	r := piRig(t)
	r.m.script = []reply{r.identifyWith(piTool)}
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	id := session.Identity{Harness: "pi", ID: "6f1f1a52-0000-4000-8000-000000000002"}
	r.terminal("pi", "--session-id", id.ID)
	r.deliver(id, 0)
	r.lists(session.Pi, id)
}

func TestOpenCodeSession(t *testing.T) {
	r := openCodeRig(t)
	r.m.script = []reply{r.identifyWith(openCodeTool)}
	r.write(".config/opencode/plugins/apk-presence/tui.ts", session.OpenCodePresence)
	id := startOpenCode(r)
	r.deliver(id, 0)
	r.terminal("opencode", "--session", id.ID)
	r.lists(session.OpenCode, id)
}

func TestOpenCodeStatus(t *testing.T) {
	r := openCodeRig(t)
	r.merge(".config/opencode/opencode.json", []any{map[string]string{"action": "shell", "resource": "*", "effect": "ask"}}, "permissions")
	r.write(".config/opencode/plugins/apk-presence/tui.ts", session.OpenCodePresence)
	option := map[string]string{"label": "One", "description": "first"}
	question := map[string]any{"question": "Which one?", "header": "Pick", "options": []any{option}}
	r.m.script = []reply{openCodeTool("touch running; until [ -e go ]; do sleep 0.1; done"),
		{Tool: "question", Args: map[string]any{"questions": []any{question}}}}
	id := startOpenCode(r)
	r.terminal("opencode", "--session", id.ID)
	r.reaches(session.OpenCode, session.Idle)
	// The terminal shows what a subagent asks.
	subagent := r.createOpenCode(map[string]any{"parentID": id.ID})
	r.send(subagent, "OPEN-0")
	r.reaches(session.OpenCode, session.Waiting)
	r.approveOpenCode(subagent)
	r.reaches(session.OpenCode, session.Working)
	r.write("work/go", "")
	r.reaches(session.OpenCode, session.Waiting)
}

func TestAntigravityInteractiveSession(t *testing.T) {
	r := agyRig(t)
	r.m.script = []reply{{Text: "ready"}, r.identifyWith(agyTool)}
	id := agyTerminal(r)
	r.deliver(id, 1)
	r.lists(session.AntigravityCLI, id)
}

func TestCodexSession(t *testing.T) {
	r := codexRig(t)
	r.m.script = []reply{r.identifyWith(codexTool)}
	r.codexExec()
	c := r.connect(r.recipient())
	// A real wake opens the user's Codex Desktop. Resume the queued input
	// with a second bundled App Server instead.
	c.Capabilities = slices.DeleteFunc(c.Capabilities, func(row session.Capability) bool { return row.Protocol == "wake" })
	ctx := context.Background()
	receipt, err := message.Inject(ctx, c, message.Message{Text: "SESSION-1"})
	if err != nil || !receipt.Submitted || receipt.Outcome != message.Accepted || receipt.Wake.Outcome != message.WakeNotAttempted {
		t.Fatalf("receipt: %+v %v", receipt, err)
	}
	client, err := codex.Start(ctx, c.Route.Executable, c.Route.Env)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Call("thread/resume", map[string]any{"threadId": c.ID}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if !r.m.has(2, "SESSION-1") {
		t.Fatal("the resumed thread did not receive the queued message")
	}
	r.stores(c, "SESSION-1")
}
