package session

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// antigravity returns the directory that every conversation of agy is under.
func (h Host) antigravity() string {
	return filepath.Join(cmp.Or(h.GeminiDir, filepath.Join(h.env("HOME"), ".gemini")), "antigravity-cli")
}

// connectAntigravity follows the presence lock of a conversation to the agy
// process that holds it, and that process to the AgentAPI address in its
// daemon file.
func connectAntigravity(ctx context.Context, h Host, c *Connection) {
	root := h.antigravity()
	if _, err := os.Stat(filepath.Join(root, "presence", c.ID+".lock")); err != nil {
		c.set(Unknown, "no agy process on this machine opened the conversation")
		return
	}
	holders, err := h.holders(ctx, c.ID+".lock")
	if err != nil {
		c.set(Unknown, "the process that holds the conversation could not be looked up: "+err.Error())
		return
	}
	if len(holders) == 0 {
		c.set(Closed, "no agy process holds the conversation")
		return
	}
	daemons, _ := filepath.Glob(filepath.Join(root, "daemon", "cli_*.json"))
	for _, path := range daemons {
		var daemon struct {
			PID       int
			HTTPPort  int    `json:"httpPort"`
			CSRFToken string `json:"csrfToken"`
			Version   string `json:"lsVersion"`
		}
		if readJSON(path, &daemon) != nil || !slices.ContainsFunc(holders, func(p Process) bool { return p.PID == daemon.PID }) {
			continue
		}
		c.Version = strings.TrimPrefix(daemon.Version, "cli-")
		c.Route = Route{Executable: "agy", Records: filepath.Join(root, "brain", c.ID, ".system_generated", "messages", "*.json"),
			Env: []string{"HOME=" + h.env("HOME"), "ANTIGRAVITY_LS_ADDRESS=localhost:" + strconv.Itoa(daemon.HTTPPort), "ANTIGRAVITY_CSRF_TOKEN=" + daemon.CSRFToken}}
		probe := exec.CommandContext(ctx, "agy", "agentapi", "get-conversation-metadata", c.ID)
		probe.Env = append(os.Environ(), c.Route.Env...)
		if output, err := probe.CombinedOutput(); err != nil {
			c.set(Unknown, "the AgentAPI does not answer: "+strings.TrimSpace(string(output)))
			return
		}
		c.set(Connectable, "")
		return
	}
	c.set(Unknown, "the agy process that holds the conversation published no AgentAPI address; -p sessions do not publish one")
}

func runningAntigravity(ctx context.Context, h Host) ([]Process, error) {
	locks, err := files(filepath.Join(h.antigravity(), "presence"), ".lock")
	if err != nil || len(locks) == 0 {
		return nil, err
	}
	return h.holders(ctx, locks...)
}

// holders returns the processes that have one of the presence locks open. An agy
// that does not get the lock closes the file, and lsof cannot tell a lock from a
// file that something else reads.
func (h Host) holders(ctx context.Context, locks ...string) ([]Process, error) {
	cmd := exec.CommandContext(ctx, "lsof", append([]string{"-w", "-Fpn", "--"}, locks...)...)
	cmd.Dir = filepath.Join(h.antigravity(), "presence")
	output, err := search(cmd)
	if err != nil {
		return nil, err
	}
	var list []Process
	pid := 0
	for line := range strings.Lines(string(output)) {
		field, value := line[0], strings.TrimSpace(line[1:])
		if field == 'p' {
			pid, _ = strconv.Atoi(value)
		} else if id, ok := strings.CutSuffix(filepath.Base(value), ".lock"); ok && field == 'n' {
			list = append(list, Process{Identity: Identity{ID: id}, PID: pid})
		}
	}
	return list, nil
}
