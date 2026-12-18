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

// Resolve returns the native directory of skill id for target and scope.
func Resolve(target, scope, id string, roots Roots) (string, error) {
	d, ok := targets[target]
	if !ok {
		return "", fmt.Errorf("unknown target %q", target)
	}
	// An external name such as "../x" would place the skill outside the host's
	// skills directory. Delete when id is no longer joined into the path.
	if id == "." || !fs.ValidPath(id) || strings.ContainsAny(id, `/\`) {
		return "", fmt.Errorf("skill id %q is not a single path segment", id)
	}
	root, skills := roots.Project, d.project
	switch scope {
	case User:
		root, skills = roots.Home, d.home+"/"+d.skills
		if d.override != nil && d.override(roots) != "" {
			root, skills = d.override(roots), d.skills
		}
	case Project:
		if skills == "" {
			return "", fmt.Errorf("the %s project skill directory is not mapped", target)
		}
	default:
		return "", fmt.Errorf("unknown scope %q", scope)
	}
	// An unset $HOME passed as "" would otherwise yield a path relative to
	// the caller's working directory. Delete when roots stop being joined.
	if root == "" {
		return "", fmt.Errorf("%s %s skills need the home or project root they live under", target, scope)
	}
	return filepath.Join(root, filepath.FromSlash(skills), id), nil
}
