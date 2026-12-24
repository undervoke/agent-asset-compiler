//go:build compat

package compat

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	models "github.com/undervoke/agent-protocol-kit/model"
	"github.com/undervoke/agent-protocol-kit/session"
)

// The cases below check that a harness takes a model and an effort as
// model.List reports them, and that listing leaves its settings as they were.
// Delete them with model.List.

// listed returns the first model with efforts whose ID has the prefix.
func (r *rig) listed(surface session.Surface, prefix, settings string) models.Model {
	r.t.Helper()
	before, _ := os.ReadFile(filepath.Join(r.home, settings))
	list, err := models.List(context.Background(), surface, models.Query{Dir: r.work, Env: r.vars})
	after, _ := os.ReadFile(filepath.Join(r.home, settings))
	i := slices.IndexFunc(list, func(m models.Model) bool { return strings.HasPrefix(m.ID, prefix) && len(m.Efforts) > 0 })
	if err != nil || i < 0 || string(before) != string(after) {
		r.t.Fatalf("%+v %v\nsettings: %s\nbefore: %s", list, err, after, before)
	}
	return list[i]
}

// sends checks what the first request of a one-shot turn carries.
func (r *rig) sends(want, name string, args ...string) {
	r.t.Helper()
	if out, err := r.command(name, args...).CombinedOutput(); err != nil {
		r.t.Fatalf("%s %v: %v %s", name, args, err, out)
	}
	if !r.m.has(0, want) {
		r.t.Errorf("%s %v did not send %s", name, args, want)
	}
}

func TestClaudeCatalog(t *testing.T) {
	r := claudeRig(t)
	m := r.listed(session.ClaudeStreamJSON, "default", ".claude/settings.json")
	r.sends(`"effort":"`+m.Efforts[0]+`"`, "claude", "-p", "--model", m.ID, "--effort", m.Efforts[0], "hi")
}

func TestCodexCatalog(t *testing.T) {
	r := codexRig(t)
	m := r.listed(session.CodexDesktop, "", ".codex/config.toml")
	r.codexServer(map[string]any{"model": m.ID, "config": map[string]any{"model_reasoning_effort": m.Efforts[0]}})
	if !r.m.has(0, `"model":"`+m.ID+`"`) || !r.m.has(0, `"effort":"`+m.Efforts[0]+`"`) {
		t.Errorf("not sent: %+v", m)
	}
}

func TestOpenCodeCatalog(t *testing.T) {
	r := openCodeRig(t)
	m := r.listed(session.OpenCode, "fake/", ".config/opencode/opencode.json")
	if m.ContextWindow != 80000 {
		t.Errorf("%+v", m)
	}
	r.sends(`"reasoning_effort":"`+m.Efforts[0]+`"`, "opencode", "run", "--standalone", "--model", m.ID+"#"+m.Efforts[0], "hi")
}

func TestPiCatalog(t *testing.T) {
	r := piRig(t)
	r.merge(".pi/agent/models.json", []any{map[string]any{"id": "open", "contextWindow": 300000, "reasoning": true}}, "providers", "fake", "models")
	m := r.listed(session.PiRPC, "fake/open", ".pi/agent/settings.json")
	if m.ContextWindow != 300000 {
		t.Errorf("%+v", m)
	}
	effort := m.Efforts[len(m.Efforts)-1] // the first one is off
	r.sends(`"reasoning_effort":"`+effort+`"`, "pi", "-p", "--model", m.ID, "--thinking", effort, "hi")
}

func TestAntigravityCatalog(t *testing.T) {
	r := agyRig(t)
	m := r.listed(session.AntigravityCLI, "", ".gemini/antigravity-cli/settings.json")
	r.sends(`"thinkingLevel":"`+strings.ToUpper(m.Efforts[0])+`"`, "agy", "--model", m.ID, "--effort", m.Efforts[0], "-p", "hi")
}

// Grok Build tells no efforts.
func TestGrokCatalog(t *testing.T) {
	r := grokRig(t)
	list, err := models.List(context.Background(), session.GrokCLI, models.Query{Dir: r.work, Env: r.vars})
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	r.sends(`"model":"fake"`, "grok", "-m", list[0].ID, "-p", "hi")
}
