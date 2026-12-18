package skill

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

const (
	User    = "user"
	Project = "project"
)

// Roots are locations the caller read from its install machine. An empty
// override falls back to its default under Home, as the host does when the
// variable is unset.
type Roots struct {
	Home             string `json:"home"`
	Project          string `json:"project"`
	XDGConfigHome    string `json:"xdg_config_home"`
	CodexHome        string `json:"codex_home"`
	PiCodingAgentDir string `json:"pi_coding_agent_dir"`
}

// scopes maps each scope to its placement contract.
var scopes = map[string]string{User: "user_skills", Project: "project_skills"}

// Resolve returns the native directory of skill id for target and scope.
func Resolve(target, scope, id string, roots Roots) (string, error) {
	h, ok := harnesses[target]
	if !ok {
		return "", fmt.Errorf("unknown target %q", target)
	}
	// An external name such as "../x" would place the skill outside the host's
	// skills directory. Delete when id is no longer joined into the path.
	if id == "." || !fs.ValidPath(id) || strings.ContainsAny(id, `/\`) {
		return "", fmt.Errorf("skill id %q is not a single path segment", id)
	}
	contract, ok := scopes[scope]
	if !ok {
		return "", fmt.Errorf("unknown scope %q", scope)
	}
	if !h.supports[contract] {
		return "", fmt.Errorf("the %s %s skill directory is not mapped", target, scope)
	}
	values := map[string]string{"home": roots.Home, "project": roots.Project,
		"xdg_config_home": roots.XDGConfigHome, "codex_home": roots.CodexHome, "pi_coding_agent_dir": roots.PiCodingAgentDir}
	for _, b := range h.bindings {
		// An unset $HOME passed as "" would otherwise yield a path relative to
		// the caller's working directory. Delete when roots stop being joined.
		if b.contract == contract && b.kind == "path" && values[b.key] != "" {
			return filepath.Join(values[b.key], filepath.FromSlash(b.value), id), nil
		}
	}
	return "", fmt.Errorf("%s %s skills need the home or project root they live under", target, scope)
}
