//go:build compat

package compat

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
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

// identity checks that a tool of the session learns the ID that the harness
// gives its hooks.
func identity(t *testing.T, surface session.Surface, r *rig, tool func(string) reply, start func(*rig)) session.Identity {
	r.m.script = []reply{tool(os.Args[0] + " identify " + r.home), {Text: "end"}}
	r.install(surface, r.bind(surface, nil))
	start(r)
	r.m.call(1)
	var id session.Identity
	if err := readJSON(filepath.Join(r.home, "identity.json"), &id); err != nil {
		t.Fatal(err)
	}
	if event := r.events()[hook.BeforeTool][0]; id != event.Identity || id.ID == "" {
		t.Fatalf("the tool runs in %+v, the hook in %+v", id, event.Identity)
	}
	return id
}

// connection checks that the route opens while the session runs and is no
// longer reported once it ended.
func connection(t *testing.T, r *rig, id session.Identity, end func()) {
	r.connect(id)
	end()
	var c session.Connection
	r.wait("the session to end", func() bool {
		var err error
		if c, err = r.host().Connect(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		return c.State != session.Connectable
	})
	t.Logf("ended: %s, %s", c.State, c.Reason)
}

func TestClaudeStreamSession(t *testing.T) {
	identity(t, session.ClaudeStreamJSON, claudeRig(t), claudeTool, func(r *rig) {
		worker(r, session.ClaudeStreamJSON, claudeStream(r))("next_action", "user", "OPEN-0")
	})
}

func TestClaudeInteractiveSession(t *testing.T) {
	r := claudeRig(t)
	id := identity(t, session.ClaudeCode, r, claudeTool, func(r *rig) { r.terminal("claude", "OPEN-0") })
	connection(t, r, id, r.quit)
}

func TestPiRPCSession(t *testing.T) {
	identity(t, session.PiRPC, piRig(t), piTool, func(r *rig) {
		worker(r, session.PiRPC, piRPC(r))("next_action", "user", "OPEN-0")
	})
}

func TestPiInteractiveSession(t *testing.T) {
	r := piRig(t)
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	id := identity(t, session.Pi, r, piTool, func(r *rig) { r.terminal("pi", "OPEN-0") })
	connection(t, r, id, r.quit)
}

func TestOpenCodeSession(t *testing.T) {
	r := openCodeRig(t)
	id := identity(t, session.OpenCode, r, openCodeTool, func(r *rig) {
		r.interactive(startOpenCode(r))("next_action", "user", "OPEN-0")
	})
	connection(t, r, id, r.stopAll)
}

func TestCodexSession(t *testing.T) {
	r := codexRig(t)
	r.connect(identity(t, session.CodexDesktop, r, codexTool, func(r *rig) { r.codexExec("OPEN-0") }))
}

func TestAntigravityACPSession(t *testing.T) {
	identity(t, session.AntigravityACP, agyRig(t), agyTool, func(r *rig) {
		worker(r, session.AntigravityACP, agyACP(r))("next_action", "user", "OPEN-0")
	})
}

func TestAntigravityInteractiveSession(t *testing.T) {
	r := agyRig(t)
	id := identity(t, session.AntigravityCLI, r, agyTool, func(r *rig) { r.terminal("agy", "--no-server", "-i", "OPEN-0") })
	connection(t, r, id, r.quit)
}
