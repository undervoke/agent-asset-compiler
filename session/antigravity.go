package session

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// connectAntigravity follows the presence lock of a conversation to the agy
// process that holds it, and that process to the AgentAPI address in its
// daemon file.
func connectAntigravity(ctx context.Context, h Host, c *Connection) {
	root := filepath.Join(cmp.Or(h.GeminiDir, filepath.Join(h.env("HOME"), ".gemini")), "antigravity-cli")
	lock := filepath.Join(root, "presence", c.ID+".lock")
	if _, err := os.Stat(lock); err != nil {
		c.set(Unknown, "no agy process on this machine opened the conversation")
		return
	}
	holder := c.holder(ctx, lock)
	if holder == "" {
		return
	}
	files, _ := filepath.Glob(filepath.Join(root, "daemon", "cli_*.json"))
	for _, path := range files {
		var daemon struct {
			PID       int
			HTTPPort  int    `json:"httpPort"`
			CSRFToken string `json:"csrfToken"`
			Version   string `json:"lsVersion"`
		}
		if readJSON(path, &daemon) != nil || strconv.Itoa(daemon.PID) != holder {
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

// holder returns the PID of the process that holds the presence lock, or sets
// why there is none.
func (c *Connection) holder(ctx context.Context, lock string) string {
	output, err := exec.CommandContext(ctx, "lsof", "-t", "--", lock).Output()
	pid := strings.TrimSpace(string(output))
	if pid != "" {
		return pid
	}
	// lsof exits 1 both when nothing holds the file and when it fails.
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 && len(exit.Stderr) == 0 {
		c.set(Closed, "no agy process holds the conversation")
	} else {
		c.set(Unknown, "the process that holds the conversation could not be looked up")
	}
	return ""
}
