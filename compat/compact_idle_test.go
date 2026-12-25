//go:build compat

package compat

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// compactsIdle covers a harness update that breaks the route or its answer:
// the consumer then resumes the full conversation, whose uncached input it
// asked to avoid. Delete each caller when its harness loses compact_idle.
func (r *rig) compactsIdle(id session.Identity) {
	r.t.Helper()
	r.send(id, "OPEN-0")
	r.m.call(0)
	var got message.IdleCompacted
	// The turn ends a little after its last answer. A refused request changes
	// nothing, so asking again is safe.
	r.wait("the turn to end", func() bool { got = r.compactIdle(id); return got.Outcome != message.CompactRefused })
	if got.Outcome != message.CompactCompleted {
		r.t.Fatalf("idle session: %+v", got)
	}
	r.send(id, "NEXT-1")
	if body := r.m.call(1); !strings.Contains(body, summarized) || !strings.Contains(body, "NEXT-1") || strings.Contains(body, "OPEN-0") {
		r.t.Fatal("the turn after the compaction does not continue from its summary")
	}
}

// refusesBusy covers the loss of the idle check: Pi would abort the user's
// running tool, and OpenCode would keep the caller waiting for the turn and
// then compact what is no longer idle. Claude Code has no caller, because it
// refuses by itself during a turn. Delete each caller with compactsIdle's.
func (r *rig) refusesBusy(id session.Identity) {
	r.t.Helper()
	r.wait("the running tool", func() bool { return r.exists("work/running") })
	got := r.compactIdle(id)
	os.WriteFile(filepath.Join(r.work, "go"), nil, 0o600)
	if got.Outcome != message.CompactRefused {
		r.t.Fatalf("busy session: %+v", got)
	}
	r.wait("the running turn, which the refused request must not end", func() bool { return r.exists("work/survived") })
}

// busyScript answers two turns, of which the second runs until it is let go.
func busyScript(tool func(string) reply) []reply {
	return []reply{{Text: "A0", Used: 5000}, tool("touch running; until [ -e go ]; do sleep 0.1; done; touch survived"), {Text: "A1"}}
}

func (r *rig) send(id session.Identity, text string) {
	r.t.Helper()
	if got, err := message.Inject(r.t.Context(), r.connect(id), message.Message{Text: text}); err != nil || got.Outcome == message.Rejected {
		r.t.Fatalf("inject: %+v %v", got, err)
	}
}

func (r *rig) compactIdle(id session.Identity) message.IdleCompacted {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), 20*time.Second)
	defer cancel()
	got, err := message.CompactIdle(ctx, r.connect(id))
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

func TestOpenCodeCompactIdle(t *testing.T) {
	r := openCodeRig(t)
	r.merge(".config/opencode/opencode.json", 0, "compaction", "keep", "tokens")
	r.m.script = busyScript(openCodeTool)
	id := startOpenCode(r)
	r.compactsIdle(id)
	r.refusesBusy(id)
}

func TestPiCompactIdle(t *testing.T) {
	r := piRig(t)
	r.merge(".pi/agent/settings.json", 0, "compaction", "keepRecentTokens")
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	r.m.script = busyScript(piTool)
	id := session.Identity{Harness: "pi", ID: "6f1f1a52-0000-4000-8000-000000000011"}
	r.terminal("pi", "--session-id", id.ID)
	r.compactsIdle(id)
	r.refusesBusy(id)
}

func TestClaudeCompactIdle(t *testing.T) {
	r := claudeRig(t)
	for name, content := range message.ClaudeCompactor() {
		r.write("compactor/"+name, content)
	}
	r.m.script = []reply{{Text: "A0", Used: 5000}, {Text: "A1"}}
	id := session.Identity{Harness: "claude-code", ID: "6f1f1a52-0000-4000-8000-000000000012"}
	r.terminal("claude", "--session-id", id.ID, "--plugin-dir", filepath.Join(r.home, "compactor"))
	r.compactsIdle(id)
}

// compactsIdle has too few turns for Hermes, which keeps both ends of a
// conversation and quotes the user in the summary.
func TestHermesCompactIdle(t *testing.T) {
	r := hermesRig(t)
	const turns = 8
	for i := range turns {
		r.m.script = append(r.m.script, reply{Text: fmt.Sprintf("ANSWER-%d", i)})
	}
	r.m.script = append(r.m.script, busyScript(hermesTool)[1:]...)
	id := startHermes(r)
	for i := range turns {
		r.send(id, "OPEN-0")
		r.m.call(i)
		r.reaches(session.Hermes, session.Idle)
	}
	if got := r.compactIdle(id); got.Outcome != message.CompactCompleted {
		t.Fatalf("idle session: %+v", got)
	}
	r.send(id, "NEXT-1")
	if body := r.m.call(turns); !strings.Contains(body, summarized) || !strings.Contains(body, "NEXT-1") || strings.Contains(body, "ANSWER-2") {
		t.Fatal("the turn after the compaction does not continue from its summary")
	}
	r.refusesBusy(id)
}
