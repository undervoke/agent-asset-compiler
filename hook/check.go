package hook

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
)

// State tells whether a harness runs an installed hook.
type State string

const (
	Ready    State = "ready"
	NotReady State = "not_ready"
	// Unknown never means that the hook will not run.
	Unknown State = "unknown"
)

// Readiness is the state of an installed hook for one event.
type Readiness struct {
	Event Name  `json:"event"`
	State State `json:"state"`
	// Reason tells what keeps the hook from running, what is not known, or
	// what a ready state rests on.
	Reason string `json:"reason,omitempty"`
}

// verdict is a Readiness before its event is known. The zero verdict means
// nothing speaks against the hook.
type verdict struct {
	state  State
	reason string
}

func no(format string, args ...any) verdict    { return verdict{NotReady, fmt.Sprintf(format, args...)} }
func maybe(format string, args ...any) verdict { return verdict{Unknown, fmt.Sprintf(format, args...)} }

// place is an installed binding and where a session starts.
type place struct {
	Binding
	surface      session.Surface
	scope        string
	path         string // of the registration
	roots        Roots
	project, cwd string // without symlinks
}

// Check reports whether a session that starts in cwd runs a binding that was
// installed for a scope, or for scope "" one that is loaded with
// Registration.Flag. It grants no trust. It reads what the harness saved, so it
// cannot see trust given for one session only, launch options that leave hooks
// out, or a policy an administrator set elsewhere than in a file. For Codex
// Desktop it asks an App Server of its own, which leaves a CODEX_HOME that Codex
// has opened before as it is, and adds an installation id, an empty temporary
// directory and the skills of Codex to another. For Grok Build it runs grok
// inspect, which adds the user guide to a GROK_HOME that has none. For Hermes
// Agent it runs hermes hooks list and hermes config get.
func Check(ctx context.Context, surface session.Surface, scope string, b Binding, roots Roots, cwd string) ([]Readiness, error) {
	registration, err := Bind(surface, b)
	if err != nil {
		return nil, err
	}
	p := place{Binding: b, surface: surface, scope: scope, roots: roots, project: resolved(roots.Project), cwd: resolved(cwd)}
	missing := map[Name]verdict{}
	// Without a file to look at, a hook that is not there would be reported as
	// ready. Delete when every surface has a flag.
	if scope == "" && registration.Flag == "" {
		return nil, fmt.Errorf("%s only runs installed hooks, so the check needs a scope", surface)
	}
	if scope != "" {
		if p.path, err = Resolve(surface, scope, b.Name, roots); err != nil {
			return nil, err
		}
		if surface != session.Hermes { // whose YAML only hermes itself reads here
			missing = p.missing(registration)
		}
	}
	held := func(Name) verdict { return holders[surface.Harness()](p) }
	switch content := []byte(registration.Content); surface.Harness() {
	case "codex":
		held = p.codex(ctx, content)
	case "grok":
		held = p.grok(ctx, content)
	case "hermes":
		held = p.hermes(ctx, content)
	}
	var list []Readiness
	for _, event := range b.Events {
		found := missing[event]
		if found.state != NotReady {
			if v := held(event); found.state == "" || v.state == NotReady {
				found = v
			}
		}
		list = append(list, Readiness{event, cmp.Or(found.state, Ready), found.reason})
	}
	return list, nil
}

// holders tell what keeps a harness from running the hooks of a place, for those
// that Check does not ask.
var holders = map[string]func(place) verdict{"claude-code": place.claude, "antigravity": place.antigravity, "pi": place.pi, "opencode": place.openCode,
	"cursor": func(place) verdict {
		return maybe("not checked for the Cursor SDK, whose settingSources option decides")
	}}

// missing reports the events whose registration is not in its file.
func (p place) missing(want Registration) map[Name]verdict {
	content, err := os.ReadFile(p.path)
	result := map[Name]verdict{}
	report := func(v verdict) map[Name]verdict {
		for _, event := range p.Events {
			result[event] = v
		}
		return result
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return report(no("%s does not exist", p.path))
	case err != nil:
		return report(maybe("%v", err))
	case !want.Shared && string(content) != want.Content:
		return report(maybe("%s is not what Bind writes for this binding", p.path))
	case !want.Shared:
		return nil
	}
	for _, row := range bindings {
		event := Name(row.contract)
		if row.harness != p.surface.Harness() || result[event].state == NotReady {
			continue
		}
		if v := p.compared(content, []byte(want.Content), row.key); v.state != "" {
			result[event] = v
		}
	}
	return result
}

// compared tells whether the file has what Bind writes for a native event.
func (p place) compared(content, want []byte, key string) verdict {
	installed, err := p.entries(content, key)
	if err != nil {
		return maybe("%s: %v", p.path, err)
	}
	wanted, _ := p.entries(want, key)
	for _, one := range wanted {
		switch {
		case slices.Contains(installed, one):
		case slices.ContainsFunc(installed, func(other entry) bool { return other.command == one.command }):
			// Such as async of Claude Code, which runs it but ignores its answer.
			return maybe("%s runs this command on %s with other options than Bind writes", p.path, key)
		default:
			return no("%s does not run this command on %s", p.path, key)
		}
	}
	return verdict{}
}

// entry is one command of a registration file. options is all that the file says
// about it and its group.
type entry struct{ command, options string }

// entries lists the commands of a registration file for a native event.
func (p place) entries(content []byte, key string) (list []entry, err error) {
	name := "hooks"
	if p.surface.Harness() == "antigravity" {
		name = p.Name
	}
	events, err := member(content, name)
	if err != nil {
		return nil, err
	}
	registered, err := member(events, key)
	if err != nil || registered == nil {
		return nil, err
	}
	var groups []map[string]any
	if err := json.Unmarshal(registered, &groups); err != nil {
		return nil, err
	}
	for _, group := range groups {
		runs, grouped := group["hooks"].([]any)
		if !grouped {
			runs = []any{group} // of an event that has no groups
		}
		delete(group, "hooks")
		for _, one := range runs {
			run, _ := one.(map[string]any)
			command, _ := run["command"].(string)
			options, _ := json.Marshal([]any{group, run})
			list = append(list, entry{command, string(options)})
		}
	}
	return list, nil
}

// member returns the value of a key in a JSON object, or nil without either.
func member(object []byte, key string) (json.RawMessage, error) {
	if object == nil {
		return nil, nil
	}
	var members map[string]json.RawMessage
	err := json.Unmarshal(object, &members)
	return members[key], err
}

// config reads settings of a harness. A file that does not exist is empty.
func config(path string, into any) error {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(content, into)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// resolved returns the path a harness knows a directory by.
func resolved(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// ancestors returns the directory and its parents, nearest first.
func ancestors(dir string) []string {
	list := []string{dir}
	for parent := filepath.Dir(dir); parent != dir; parent = filepath.Dir(dir) {
		dir = parent
		list = append(list, dir)
	}
	return list
}

// repository returns the root of the git repository that holds a directory,
// and that of the main checkout when it is in a linked worktree.
func repository(dir string) (root, main string) {
	for _, at := range ancestors(dir) {
		link := filepath.Join(at, ".git")
		if _, err := os.Stat(link); err != nil {
			continue
		}
		content, _ := os.ReadFile(link)
		target := strings.TrimSpace(strings.TrimPrefix(string(content), "gitdir:"))
		if checkout, _, ok := strings.Cut(target, "/.git/worktrees/"); ok {
			return at, checkout
		}
		return at, at
	}
	return "", ""
}
