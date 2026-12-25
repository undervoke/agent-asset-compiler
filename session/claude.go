package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// connectClaude reads the registry each Claude Code process keeps of itself:
// <pid>.json names the inbox socket, and <pid>.<hash>.key holds the token that
// lets another process write to it.
func connectClaude(ctx context.Context, h Host, c *Connection) {
	root := h.dir("CLAUDE_CONFIG_DIR", ".claude")
	entries, _ := filepath.Glob(filepath.Join(root, "sessions", "*.json"))
	for _, path := range entries {
		var entry struct {
			PID                 int
			SessionID           string `json:"sessionId"`
			ProcStart           string `json:"procStart"`
			Version             string
			MessagingSocketPath string `json:"messagingSocketPath"`
		}
		if readJSON(path, &entry) != nil || entry.SessionID != c.ID {
			continue
		}
		c.Version = entry.Version
		if entry.MessagingSocketPath == "" {
			c.set(Unknown, "the session runs without an inbox")
			return
		}
		c.Route = Route{Address: entry.MessagingSocketPath, Records: filepath.Join(root, "projects", "*", c.ID+".jsonl"),
			Secret:   claudeToken(filepath.Join(root, "sessions"), entry.PID, entry.ProcStart),
			Requests: filepath.Join(root, "apk", "compact")}
		c.dial(ctx, entry.MessagingSocketPath)
		if c.State == Connectable && c.Route.Secret == "" {
			c.set(Unknown, "the session's inbox token is not readable")
		}
		return
	}
	c.set(Unknown, "no running Claude Code process registered this session; --bare sessions do not register an inbox")
}

// claudeToken returns the inbox token of one process. A leftover key can
// belong to an earlier process with the same PID, which procStart tells apart.
func claudeToken(dir string, pid int, procStart string) string {
	keys, _ := filepath.Glob(filepath.Join(dir, fmt.Sprintf("%d.*.key", pid)))
	for _, path := range keys {
		var key struct {
			PeerToken string `json:"peerToken"`
			ProcStart string `json:"procStart"`
		}
		if readJSON(path, &key) == nil && key.ProcStart == procStart {
			return key.PeerToken
		}
	}
	return ""
}

var claudeStatus = map[string]Status{"busy": Working, "waiting": Waiting, "idle": Idle}

// runningClaude asks Claude Code, which documents this listing for scripts.
func runningClaude(ctx context.Context, h Host) ([]Process, error) {
	cmd := exec.CommandContext(ctx, "claude", "agents", "--json")
	cmd.Env = append(os.Environ(), "HOME="+h.env("HOME"), "CLAUDE_CONFIG_DIR="+h.env("CLAUDE_CONFIG_DIR"))
	// A launcher script that is killed leaves the real command running, which
	// keeps the output open.
	cmd.WaitDelay = 100 * time.Millisecond
	output, err := cmd.Output()
	if err != nil {
		return nil, failure("claude agents --json", err)
	}
	var sessions []struct {
		PID        int
		SessionID  string `json:"sessionId"`
		Status     string
		WaitingFor string `json:"waitingFor"`
	}
	if err := json.Unmarshal(output, &sessions); err != nil {
		return nil, fmt.Errorf("claude agents --json: %w", err)
	}
	var list []Process
	for _, s := range sessions {
		// A background session stays listed after its process ended.
		if s.PID == 0 || s.SessionID == "" {
			continue
		}
		p := Process{Identity: Identity{ID: s.SessionID}, PID: s.PID, Status: claudeStatus[s.Status]}
		// It tells this while no turn runs, as when /model is open.
		if p.Status == Waiting && s.WaitingFor == "dialog open" {
			p.Status = Idle
		}
		list = append(list, p)
	}
	return list, nil
}
