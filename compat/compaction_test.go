//go:build compat

package compat

import (
	"testing"

	models "github.com/undervoke/agent-protocol-kit/model"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The cases below check that a harness starts to compact where model.CompactAt
// says, and that session.Read finds what it then keeps. Delete them with
// model.CompactAt, unless session still reads compactions.

// compacts fills the context in one turn up to a little below the target, and
// then a little above it. run starts the turn with the options of the plan.
func (r *rig) compacts(surface session.Surface, target models.Target, call func(string) reply, run func(args []string)) {
	r.t.Helper()
	c, err := models.CompactAt(surface, target)
	args := r.apply(surface, tool.Plan{Settings: c.Settings, Args: c.Args}, err)
	for name, value := range c.Env {
		r.vars = append(r.vars, name+"="+value)
	}
	below, above := call("echo hi"), call("echo hi")
	below.Used, above.Used = target.Tokens-500, target.Tokens+500
	r.m.script = []reply{below, above, {Text: "end"}}
	run(args)
	if c.Starts != target.Tokens || r.m.has(1, summarized) || !r.m.has(2, summarized) {
		r.t.Errorf("starts at %d; compacted below the target: %v, above it: %v", c.Starts, r.m.has(1, summarized), r.m.has(2, summarized))
	}
	if surface.Harness() != "grok" { // session.Read does not read it
		r.keeps(surface, 2)
	}
}

func TestClaudeCompaction(t *testing.T) {
	r := claudeRig(t)
	r.compacts(session.ClaudeStreamJSON, models.Target{Tokens: 120000, Scope: models.Scope{Launch: true}}, claudeTool, func(args []string) {
		r.prompt(claudeStream(r, args...))
	})
}

func TestCodexCompaction(t *testing.T) {
	r := codexRig(t)
	r.compacts(session.CodexDesktop, models.Target{Tokens: 60000}, codexTool, func([]string) { r.codexServer(map[string]any{}) })
}

func TestOpenCodeCompaction(t *testing.T) {
	r := openCodeRig(t)
	r.compacts(session.OpenCode, models.Target{Tokens: 60000, Window: 80000}, openCodeTool, func([]string) {
		r.promptOpenCode()
	})
}

func TestPiCompaction(t *testing.T) {
	r := piRig(t)
	r.merge(".pi/agent/models.json", []any{map[string]any{"id": "sized", "contextWindow": 128000}}, "providers", "fake", "models")
	r.merge(".pi/agent/settings.json", "sized", "defaultModel")
	// Pi otherwise finds nothing to summarize in a turn as short as this.
	r.merge(".pi/agent/settings.json", 0, "compaction", "keepRecentTokens")
	r.compacts(session.PiRPC, models.Target{Tokens: 60000, Window: 128000}, piTool, func([]string) {
		r.prompt(piRPC(r))
	})
}

func TestAntigravityCompaction(t *testing.T) {
	r := agyRig(t)
	r.compacts(session.AntigravityACP, models.Target{Tokens: 60000, Scope: models.Scope{Launch: true}}, agyTool, func([]string) {
		r.prompt(agyACP(r))
	})
}

func TestGrokCompaction(t *testing.T) {
	r := grokRig(t)
	r.compacts(session.GrokACP, models.Target{Tokens: 64000, Window: 128000}, grokTool, func([]string) {
		r.prompt(grokACP(r))
	})
}
