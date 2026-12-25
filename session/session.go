// Package session names agent sessions, finds the route into one, and reports
// what the surface it runs on supports.
package session

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// Surface is one way to reach a harness. An interactive session and a worker
// the caller launched are separate surfaces of the same harness.
type Surface string

const (
	OpenCode         Surface = "opencode"
	AntigravityCLI   Surface = "antigravity-cli"
	ClaudeCode       Surface = "claude-code"
	CodexDesktop     Surface = "codex-desktop"
	Pi               Surface = "pi"
	GrokCLI          Surface = "grok-cli"
	Hermes           Surface = "hermes"
	CursorSDK        Surface = "cursor-sdk"
	AntigravityACP   Surface = "antigravity-acp"
	ClaudeStreamJSON Surface = "claude-stream-json"
	PiRPC            Surface = "pi-rpc"
	GrokACP          Surface = "grok-acp"
)

//go:embed surfaces.tsv
var surfacesTable string

type surface struct {
	id           Surface
	harness, env string
	interactive  bool
}

var surfaces = func() (list []surface) {
	for _, r := range host.Rows(surfacesTable) {
		list = append(list, surface{Surface(r[0]), r[1], r[3], r[2] == "interactive"})
	}
	return list
}()

// Harness returns the harness a surface belongs to, which is also its skill
// target, or "" for an unknown surface.
func (s Surface) Harness() string {
	for _, known := range surfaces {
		if known.id == s {
			return known.harness
		}
	}
	return ""
}

// interactive returns the surface of the sessions a user opens in a harness, or
// "" when APK reaches none.
func interactive(harness string) Surface {
	for _, known := range surfaces {
		if known.interactive && known.harness == harness {
			return known.id
		}
	}
	return ""
}

// Identity addresses one session.
type Identity struct {
	Harness string `json:"harness"`
	ID      string `json:"session_id"`
}

// Host reads the machine a harness runs on. The zero value reads this process.
type Host struct {
	Getenv func(string) string
	// GeminiDir is the --gemini_dir that agy was started with, which no variable
	// tells. Empty means ~/.gemini.
	GeminiDir string
}

func (h Host) env(name string) string {
	if h.Getenv == nil {
		return os.Getenv(name)
	}
	return h.Getenv(name)
}

// dir returns the directory an environment variable names, or its default
// under the home directory.
func (h Host) dir(variable, fallback string) string {
	if dir := h.env(variable); variable != "" && dir != "" {
		return dir
	}
	return filepath.Join(h.env("HOME"), filepath.FromSlash(fallback))
}

// Current identifies the session that spawned this process. A worker inherits
// the variables of the session that launched it, so two harnesses can both
// claim the process; choosing one would address the wrong session.
func (h Host) Current() (Identity, error) {
	var found []Identity
	for _, s := range surfaces {
		if id := h.env(s.env); s.interactive && id != "" {
			found = append(found, Identity{s.harness, id})
		}
	}
	switch len(found) {
	case 0:
		return Identity{}, fmt.Errorf("no harness exported a session ID to this process")
	case 1:
		return found[0], nil
	}
	var names []string
	for _, id := range found {
		names = append(names, id.Harness)
	}
	return Identity{}, fmt.Errorf("the environment names sessions of %s", strings.Join(names, " and "))
}

// Variables names the environment variables in which Current finds a session. A
// process inherits them, so a caller that starts a harness from within a session
// removes them: Current can find both sessions otherwise.
func Variables() (names []string) {
	for _, s := range surfaces {
		if s.interactive {
			names = append(names, s.env)
		}
	}
	return names
}
