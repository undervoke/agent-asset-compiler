//go:build compat

package compat

import (
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/skill"
)

// place compiles a skill and writes it where Resolve says.
func (r *rig) place(surface session.Surface, scope string, source skill.Source) {
	r.t.Helper()
	source.Name = source.Description + "-skill"
	source.Body = "BODY\n"
	target := surface.Harness()
	result, err := skill.Compile(target, source)
	if err != nil {
		r.t.Fatal(err)
	}
	dir, err := skill.Resolve(target, scope, source.Name, skill.Roots{Home: r.home, Project: r.work})
	if err != nil {
		r.t.Fatal(err)
	}
	base, _ := filepath.Rel(r.home, dir)
	for name, file := range result.Files() {
		r.write(filepath.Join(base, name), file.Content)
	}
}

// skills checks that the harness offers the model the skills of both scopes,
// but not one that only the user may invoke.
func skills(t *testing.T, surface session.Surface, r *rig, start func(*rig)) {
	r.place(surface, skill.User, skill.Source{Description: "in-user-scope"})
	r.place(surface, skill.Project, skill.Source{Description: "in-project-scope"})
	r.place(surface, skill.User, skill.Source{Description: "explicit", InvocationPolicy: skill.ExplicitOnly})
	start(r)
	r.m.call(0)
	for text, want := range map[string]bool{"in-user-scope-skill": true, "in-project-scope-skill": true, "explicit-skill": false} {
		if r.m.has(0, text) != want {
			t.Errorf("%s offered: %v", text, !want)
		}
	}
}

func TestClaudeStreamSkill(t *testing.T) {
	skills(t, session.ClaudeStreamJSON, claudeRig(t), func(r *rig) {
		worker(r, session.ClaudeStreamJSON, claudeStream(r))("next_action", "user", "OPEN-0")
	})
}

func TestClaudeInteractiveSkill(t *testing.T) {
	skills(t, session.ClaudeCode, claudeRig(t), func(r *rig) { r.terminal("claude", "OPEN-0") })
}

func TestPiRPCSkill(t *testing.T) {
	skills(t, session.PiRPC, piRig(t), func(r *rig) {
		worker(r, session.PiRPC, piRPC(r))("next_action", "user", "OPEN-0")
	})
}

func TestPiInteractiveSkill(t *testing.T) {
	skills(t, session.Pi, piRig(t), func(r *rig) { r.terminal("pi", "OPEN-0") })
}

func TestOpenCodeSkill(t *testing.T) {
	skills(t, session.OpenCode, openCodeRig(t), func(r *rig) {
		r.interactive(startOpenCode(r))("next_action", "user", "OPEN-0")
	})
}

func TestCodexSkill(t *testing.T) {
	skills(t, session.CodexDesktop, codexRig(t), func(r *rig) { r.codexExec("OPEN-0") })
}

func TestAntigravityACPSkill(t *testing.T) {
	skills(t, session.AntigravityACP, agyRig(t), func(r *rig) {
		worker(r, session.AntigravityACP, agyACP(r))("next_action", "user", "OPEN-0")
	})
}

func TestAntigravityInteractiveSkill(t *testing.T) {
	skills(t, session.AntigravityCLI, agyRig(t), func(r *rig) { r.terminal("agy", "--no-server", "-i", "OPEN-0") })
}
