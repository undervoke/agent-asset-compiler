package session

import (
	"context"
	"fmt"
	"path/filepath"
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
			Secret: claudeToken(filepath.Join(root, "sessions"), entry.PID, entry.ProcStart)}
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
