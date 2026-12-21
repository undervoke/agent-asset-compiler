package skill

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

const (
	User    = "user"
	Project = "project"
)

// Roots are locations the caller read from its install machine.
type Roots = host.Roots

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
	for _, b := range h.bindings {
		if b.contract != contract || b.kind != "path" {
			continue
		}
		if dir := roots.Join(b.key, b.value); dir != "" {
			return filepath.Join(dir, id), nil
		}
	}
	return "", fmt.Errorf("%s %s skills need the home or project root they live under", target, scope)
}
