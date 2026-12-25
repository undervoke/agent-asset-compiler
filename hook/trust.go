package hook

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/session"
)

// elsewhere reports a project file for a session that starts in another
// directory. within tells whether the harness also looks from below the project.
func (p place) elsewhere(within bool) verdict {
	if p.scope != "project" || p.cwd == p.project || within && slices.Contains(ancestors(p.cwd), p.project) {
		return verdict{}
	}
	return no("%s does not read the hooks of %s when it starts in %s", p.surface, p.project, p.cwd)
}

// managedClaude is where an administrator sets policy for Claude Code.
var managedClaude = map[string]string{"darwin": "/Library/Application Support/ClaudeCode/managed-settings.json", "linux": "/etc/claude-code/managed-settings.json",
	"windows": `C:\Program Files\ClaudeCode\managed-settings.json`}

// claude knows that Claude Code runs no hook, not even one of the user, before
// the folder is trusted. A worker never asks and counts the folder as trusted.
func (p place) claude() verdict {
	if v := p.elsewhere(false); v.state != "" {
		return v
	}
	var off *bool // the last file that decides
	home := cmp.Or(p.roots.ClaudeConfigDir, filepath.Join(p.roots.Home, ".claude"))
	for _, path := range []string{filepath.Join(home, "settings.json"), filepath.Join(p.cwd, ".claude/settings.json"), filepath.Join(p.cwd, ".claude/settings.local.json"), managedClaude[runtime.GOOS]} {
		var settings struct{ DisableAllHooks, AllowManagedHooksOnly *bool }
		if err := config(path, &settings); err != nil {
			return maybe("%v", err)
		}
		// A project cannot turn on what the user turned off.
		ignored := path == filepath.Join(p.cwd, ".claude/settings.json") && settings.DisableAllHooks != nil && !*settings.DisableAllHooks
		if settings.DisableAllHooks != nil && !ignored {
			off = settings.DisableAllHooks
		}
		if path == managedClaude[runtime.GOOS] && settings.AllowManagedHooksOnly != nil && *settings.AllowManagedHooksOnly {
			return no("%s allows only managed hooks", path)
		}
	}
	switch {
	case off != nil && *off:
		return no("disableAllHooks is set")
	case p.surface == session.ClaudeStreamJSON:
		return verdict{}
	}
	return p.claudeTrust()
}

func (p place) claudeTrust() verdict {
	path := filepath.Join(cmp.Or(p.roots.ClaudeConfigDir, p.roots.Home), ".claude.json")
	var state struct {
		Projects map[string]struct{ HasTrustDialogAccepted bool }
	}
	if err := config(path, &state); err != nil {
		return maybe("%v", err)
	}
	// Trust in a folder covers those below it up to the next repository.
	root, main := repository(p.cwd)
	covering := []string{main}
	for _, dir := range ancestors(p.cwd) {
		covering = append(covering, dir)
		if dir == root {
			break
		}
	}
	for _, dir := range covering {
		if dir != "" && state.Projects[dir].HasTrustDialogAccepted {
			return verdict{}
		}
	}
	return no("the folder is not trusted, so Claude Code asks at the start and holds hooks back until it is accepted")
}

// antigravity knows that the CLI asks about an untrusted folder before it does
// anything, and that trust does not cover the folders below. A worker does not
// ask.
func (p place) antigravity() verdict {
	root, _ := repository(p.cwd)
	if v := p.elsewhere(root != "" && slices.Contains(ancestors(p.project), root)); v.state != "" {
		return v
	}
	var groups map[string]struct{ Enabled *bool }
	if err := config(p.path, &groups); err != nil {
		return maybe("%v", err)
	}
	if enabled := groups[p.Name].Enabled; enabled != nil && !*enabled {
		return no("%s has it turned off", p.path)
	}
	if p.surface == session.AntigravityACP {
		return verdict{}
	}
	var settings struct{ TrustedWorkspaces []string }
	if err := config(filepath.Join(p.roots.Home, ".gemini/antigravity-cli/settings.json"), &settings); err != nil {
		return maybe("%v", err)
	}
	if slices.ContainsFunc(settings.TrustedWorkspaces, func(dir string) bool { return resolved(dir) == p.cwd }) {
		return verdict{}
	}
	return no("the folder is not trusted, so Antigravity CLI asks before it starts")
}

// pi knows that Pi asks for trust only for what a project brings.
func (p place) pi() verdict {
	if p.scope == "" {
		return verdict{}
	}
	if v := p.elsewhere(false); v.state != "" {
		return v
	}
	home := cmp.Or(p.roots.PiCodingAgentDir, filepath.Join(p.roots.Home, ".pi/agent"))
	var user, own struct {
		DefaultProjectTrust string
		Extensions          []string
	}
	settings := filepath.Join(filepath.Dir(filepath.Dir(p.path)), "settings.json")
	stored := map[string]*bool{}
	if err := errors.Join(config(filepath.Join(home, "settings.json"), &user), config(settings, &own), config(filepath.Join(home, "trust.json"), &stored)); err != nil {
		return maybe("%v", err)
	}
	if v := p.excluded(own.Extensions, settings); v.state != "" || p.scope == "user" {
		return v
	}
	for _, dir := range ancestors(p.cwd) {
		if trusted := stored[dir]; trusted != nil && *trusted {
			return verdict{}
		} else if trusted != nil {
			return no("Pi was told not to trust %s", dir)
		}
	}
	switch {
	case user.DefaultProjectTrust == "always":
		return verdict{}
	case user.DefaultProjectTrust == "never":
		return no("the folder is not trusted and defaultProjectTrust is never")
	case p.surface == session.PiRPC:
		return no("the folder is not trusted, and Pi does not ask in RPC mode")
	}
	return no("the folder is not trusted, so Pi asks at the start")
}

// excluded reads the entries of Pi's extensions setting that leave files out.
func (p place) excluded(extensions []string, settings string) verdict {
	for _, entry := range extensions {
		switch {
		case entry == "-extensions/"+p.Name+".ts" || entry == "-"+p.path:
			return no("%s excludes it", settings)
		case strings.HasPrefix(entry, "!"):
			return maybe("%s excludes %s, which may cover it", settings, entry[1:])
		}
	}
	return verdict{}
}

// openCode knows that OpenCode asks for no trust in server plugins.
func (p place) openCode() verdict {
	if v := p.elsewhere(true); v.state != "" {
		return v
	}
	dirs := []string{filepath.Join(cmp.Or(p.roots.XDGConfigHome, filepath.Join(p.roots.Home, ".config")), "opencode")}
	above := ancestors(p.cwd)
	slices.Reverse(above)
	dirs = append(dirs, above...)
	for _, dir := range above {
		// Any of these counts more than every file outside of one.
		dirs = append(dirs, filepath.Join(dir, ".opencode"))
	}
	var off string
	for _, dir := range dirs {
		for _, name := range []string{"opencode.json", "opencode.jsonc"} {
			path := filepath.Join(dir, name)
			var settings struct{ Plugins []any }
			if err := config(path, &settings); err != nil {
				return maybe("%v", err)
			}
			for _, entry := range settings.Plugins {
				id, _ := entry.(string)
				pattern, removes := strings.CutPrefix(id, "-")
				family, wide := strings.CutSuffix(pattern, ".*")
				if pattern == p.Name || pattern == "*" || wide && strings.HasPrefix(p.Name, family+".") {
					off = map[bool]string{true: path}[removes]
				}
			}
		}
	}
	if off != "" {
		return no("%s disables it", off)
	}
	return verdict{}
}

// codex asks an App Server of the bundled CLI, because Codex runs only a hook
// whose hash the user accepted and only Codex knows that hash.
func (p place) codex(ctx context.Context, content []byte) func(Name) verdict {
	list := sync.OnceValues(func() ([]codexHook, error) { return p.listCodex(ctx) })
	return func(event Name) verdict {
		listed, err := list()
		if err != nil {
			return maybe("the App Server of the bundled CLI: %v", err)
		}
		v := p.first(event, content, func(key, command string) verdict { return p.codexTrust(listed, key, command) })
		if v.state == "" {
			return verdict{Ready, "as an App Server of the bundled CLI reports; Codex Desktop itself was not asked"}
		}
		return v
	}
}

// first returns what holds back a native event behind this one, if any does.
func (p place) first(event Name, content []byte, holds func(key, command string) verdict) verdict {
	for _, row := range bindings {
		if row.harness != p.surface.Harness() || row.contract != string(event) {
			continue
		}
		wanted, _ := p.entries(content, row.key)
		if v := holds(row.key, wanted[0].command); v.state != "" {
			return v
		}
	}
	return verdict{}
}

type codexHook struct {
	EventName, SourcePath, Command, TrustStatus string
	Enabled                                     bool
}

func (p place) listCodex(ctx context.Context) ([]codexHook, error) {
	home := cmp.Or(p.roots.CodexHome, filepath.Join(p.roots.Home, ".codex"))
	client, err := codex.Probe(ctx, "", append(os.Environ(), "HOME="+p.roots.Home, "CODEX_HOME="+home))
	if err != nil {
		return nil, err
	}
	defer client.Close()
	var listed struct{ Data []struct{ Hooks []codexHook } }
	if err := client.Call("hooks/list", map[string]any{"cwds": []string{p.cwd}}, &listed); err != nil {
		return nil, err
	}
	var hooks []codexHook
	for _, at := range listed.Data {
		hooks = append(hooks, at.Hooks...)
	}
	return hooks, nil
}

func (p place) codexTrust(listed []codexHook, key, command string) verdict {
	i := slices.IndexFunc(listed, func(h codexHook) bool {
		return strings.EqualFold(h.EventName, key) && h.Command == command && resolved(h.SourcePath) == resolved(p.path)
	})
	switch {
	case i < 0:
		return no("Codex Desktop does not read %s when it starts in %s; it skips a project it does not trust", p.path, p.cwd)
	case !listed[i].Enabled:
		return no("the user turned the hook for %s off", key)
	}
	switch status := listed[i].TrustStatus; status {
	case "trusted":
		return verdict{}
	case "untrusted":
		return no("the user has not accepted the hook for %s in Codex Desktop", key)
	case "modified":
		return no("the hook for %s changed after the user accepted it", key)
	default:
		return maybe("the App Server of the bundled CLI reports the hook for %s as %q", key, status)
	}
}

// grok asks Grok Build for the hooks of a session in this folder. Which of them
// the user turned off is only in a file, whose lines have no documented form.
func (p place) grok(ctx context.Context, content []byte) func(Name) verdict {
	home := cmp.Or(p.roots.GrokHome, filepath.Join(p.roots.Home, ".grok"))
	inspect := sync.OnceValues(func() (grokReport, error) { return p.inspectGrok(ctx, home) })
	return func(event Name) verdict {
		report, err := inspect()
		if err != nil {
			return maybe("%v", err)
		}
		return p.first(event, content, func(key, command string) verdict { return p.grokTrust(report, key, command) })
	}
}

type grokReport struct {
	off            []string // the lines of disabled-hooks
	ProjectTrusted bool
	Permissions    struct {
		Enforced []struct {
			Setting, Source string
			Enabled         bool
		}
	}
	Hooks []struct {
		Event, Target       string
		Source              struct{ Path string }
		WaitsForFolderTrust bool
	}
}

func (p place) inspectGrok(ctx context.Context, home string) (report grokReport, err error) {
	cmd := exec.CommandContext(ctx, "grok", "inspect", "--json")
	cmd.Dir, cmd.Env = p.cwd, append(os.Environ(), "HOME="+p.roots.Home, "GROK_HOME="+home, "GROK_DISABLE_AUTOUPDATER=1")
	output, err := cmd.Output()
	if err != nil {
		return report, fmt.Errorf("grok inspect: %w", err)
	}
	if err := json.Unmarshal(output, &report); err != nil {
		return report, fmt.Errorf("grok inspect: %w", err)
	}
	off, err := os.ReadFile(filepath.Join(home, "disabled-hooks"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return report, err
	}
	report.off = strings.Split(string(off), "\n")
	return report, nil
}

// grokTrust knows that Grok Build asks about an untrusted folder at the start of
// a terminal. A worker does not ask and runs the hooks of the user anyway.
func (p place) grokTrust(report grokReport, key, command string) verdict {
	for _, policy := range report.Permissions.Enforced {
		if policy.Setting == "nonManagedHooks" && !policy.Enabled {
			return no("%s allows only managed hooks", policy.Source)
		}
	}
	dir := resolved(filepath.Dir(p.path))
	for _, hook := range report.Hooks {
		if !strings.EqualFold(strings.ReplaceAll(hook.Event, "_", ""), key) || hook.Target != command || resolved(hook.Source.Path) != dir {
			continue
		}
		name := "/" + p.Name + ":" + hook.Event + "[0].hooks[0]"
		if p.scope == "project" {
			name += " in " + dir
		}
		switch {
		case slices.ContainsFunc(report.off, func(line string) bool { return strings.HasSuffix(line, name) }):
			return no("the user turned the hook for %s off", key)
		case hook.WaitsForFolderTrust && p.surface == session.GrokCLI:
			return no("the folder is not trusted, so Grok Build asks at the start and holds hooks back until it is accepted")
		}
		return verdict{}
	}
	if p.scope == "project" && !report.ProjectTrusted {
		return no("the folder is not trusted, so Grok Build does not read its hooks")
	}
	return no("Grok Build does not read %s when it starts in %s", p.path, p.cwd)
}

// hermes asks Hermes Agent for the hooks in its config.yaml. It cannot see the
// HERMES_ACCEPT_HOOKS of a gateway.
func (p place) hermes(ctx context.Context, content []byte) func(Name) verdict {
	list := sync.OnceValues(func() (string, error) { return p.askHermes(ctx, "hooks", "list") })
	// An approval covers the command, whatever tools and options the entry has.
	installed := sync.OnceValues(func() (string, error) { return p.askHermes(ctx, "config", "get", "hooks", "--json") })
	return func(event Name) verdict {
		listed, err := list()
		if err != nil {
			return maybe("%v", err)
		}
		return p.first(event, content, func(key, command string) verdict {
			if v := p.hermesTrust(ctx, listed, key, command); v.state != "" {
				return v
			}
			hooks, err := installed()
			if err != nil {
				return maybe("%v", err)
			}
			return p.compared([]byte(`{"hooks":`+hooks+`}`), content, key)
		})
	}
}

// hermesTrust reads the lines that hermes prints below the name of an event.
func (p place) hermesTrust(ctx context.Context, listed, key, command string) verdict {
	_, section, _ := strings.Cut(listed, "\n  ["+key+"]\n")
	section, _, _ = strings.Cut(section, "\n\n")
	_, line, found := strings.Cut("\n"+section, "\n    - "+command+" ")
	if !found {
		return no("%s does not run this command on %s", p.path, key)
	}
	line, _, _ = strings.Cut(line, "\n")
	if strings.HasSuffix(line, "✓ allowed)") {
		return verdict{}
	}
	switch accepts, err := p.askHermes(ctx, "config", "get", "hooks_auto_accept"); {
	case err != nil:
		return maybe("the user has not approved the hook for %s: %v", key, err)
	case strings.TrimSpace(accepts) == "true":
		return maybe("hooks_auto_accept approves the hook for %s once Hermes Agent loads it", key)
	}
	return no("the user has not approved the hook for %s, which hermes asks about when it starts in a terminal", key)
}

func (p place) askHermes(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "hermes", args...)
	cmd.Dir, cmd.Env = p.cwd, append(os.Environ(), "HOME="+p.roots.Home, "HERMES_HOME="+filepath.Dir(p.path))
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("hermes %s: %w", strings.Join(args, " "), err)
	}
	return string(output), nil
}
