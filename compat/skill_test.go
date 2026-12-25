//go:build compat

package compat

import (
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/skill"
)

// A stale project path hides the skill; a misspelled description key can
// advertise the body instead. Retire with each harness's project layout.
func (r *rig) projectSkill(harness string) {
	r.t.Helper()
	source := skill.Source{Name: "apk-example", Description: "Review an APK fixture", Body: "Review the fixture."}
	result, err := skill.Compile(harness, source)
	if err != nil {
		r.t.Fatal(err)
	}
	dir, err := skill.Resolve(harness, skill.Project, source.Name, skill.Roots{Home: r.home, Project: r.work})
	if err != nil {
		r.t.Fatal(err)
	}
	base, _ := filepath.Rel(r.home, dir)
	for name, file := range result.Files() {
		r.write(filepath.Join(base, name), file.Content)
	}
}

func (r *rig) offeredSkill() {
	r.t.Helper()
	if !r.m.has(0, "apk-example") || !r.m.has(0, "Review an APK fixture") {
		r.t.Error("the model did not receive the project's skill and description")
	}
}

func TestClaudeStreamSkill(t *testing.T) {
	r := claudeRig(t)
	r.projectSkill("claude-code")
	r.prompt(claudeStream(r))
	r.offeredSkill()
}

func TestPiRPCSkill(t *testing.T) {
	r := piRig(t)
	r.projectSkill("pi")
	r.prompt(piRPC(r))
	r.offeredSkill()
}

func TestOpenCodeSkill(t *testing.T) {
	r := openCodeRig(t)
	r.projectSkill("opencode")
	r.promptOpenCode()
	r.offeredSkill()
}

func TestCodexSkill(t *testing.T) {
	r := codexRig(t)
	r.projectSkill("codex")
	r.codexExec()
	// The bundled CLI advertises the name and file location.
	if !r.m.has(0, "apk-example") {
		t.Error("the model did not receive the project's skill")
	}
}

func TestAntigravityACPSkill(t *testing.T) {
	r := agyRig(t)
	r.projectSkill("antigravity")
	r.prompt(agyACP(r))
	r.offeredSkill()
}

func TestGrokACPSkill(t *testing.T) {
	r := grokRig(t)
	r.projectSkill("grok")
	r.prompt(grokACP(r, "--trust"))
	r.offeredSkill()
}

func TestHermesSkill(t *testing.T) {
	r := hermesRig(t)
	r.write("work/.git/HEAD", "ref: refs/heads/main\n")
	r.merge(".hermes/config.yaml", []any{r.work}, "skills", "trusted_project_dirs")
	r.projectSkill("hermes")
	r.send(startHermes(r), "OPEN-0")
	r.offeredSkill()
}
