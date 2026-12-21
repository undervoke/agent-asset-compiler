package hook

import (
	"cmp"
	"context"
	"errors"
	"os"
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
		for _, row := range bindings {
			if row.harness != "codex" || row.contract != string(event) {
				continue
			}
			wanted, _ := p.entries(content, row.key)
			if v := p.codexTrust(listed, row.key, wanted[0].command); v.state != Ready {
				return v
			}
		}
		return verdict{Ready, "as an App Server of the bundled CLI reports; Codex Desktop itself was not asked"}
	}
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
		return verdict{state: Ready}
	case "untrusted":
		return no("the user has not accepted the hook for %s in Codex Desktop", key)
	case "modified":
		return no("the hook for %s changed after the user accepted it", key)
	default:
		return maybe("the App Server of the bundled CLI reports the hook for %s as %q", key, status)
	}
}
