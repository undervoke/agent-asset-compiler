// Package codex calls the App Server of the CLI bundled with Codex Desktop.
package codex

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/undervoke/agent-protocol-kit/internal/jsonrpc"
)

// Desktop is the macOS application that owns interactive threads. Its own App
// Server speaks private stdio, so a caller starts another one on the same
// CODEX_HOME.
const Desktop = "/Applications/ChatGPT.app"

const Executable = Desktop + "/Contents/Resources/codex-cli/bin/codex"

// Client is one App Server process.
type Client struct {
	*jsonrpc.Client
	Version string
	state   string // directory to remove with the process
}

// Probe starts an App Server that only answers questions. It keeps its
// databases in a directory of its own and leaves plugins alone, so that in a
// CODEX_HOME that Codex has opened before no file changes, not even beside a
// running Codex Desktop.
func Probe(ctx context.Context, dir string, env []string, options ...string) (*Client, error) {
	state, err := os.MkdirTemp("", "apk-codex-")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, Executable, append([]string{"app-server", "--listen", "stdio://", "--disable", "plugins"}, options...)...)
	cmd.Dir, cmd.Env = dir, append(env, "CODEX_SQLITE_HOME="+state)
	c, err := start(cmd)
	if err != nil {
		os.RemoveAll(state)
		return nil, err
	}
	c.state = state
	return c, nil
}

func Start(ctx context.Context, executable string, env []string) (*Client, error) {
	cmd := exec.CommandContext(ctx, executable, "app-server", "--listen", "stdio://")
	cmd.Env = append(os.Environ(), env...)
	return start(cmd)
}

func start(cmd *exec.Cmd) (*Client, error) {
	process, err := jsonrpc.Start(cmd, "")
	if err != nil {
		return nil, err
	}
	c := &Client{Client: process}
	var server struct{ UserAgent string }
	if err := c.Call("initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "agent-protocol-kit", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, &server); err != nil {
		c.Close()
		return nil, err
	}
	// The user agent starts with "<client name>/<codex version> ".
	fmt.Sscanf(server.UserAgent, "agent-protocol-kit/%s", &c.Version)
	return c, c.Notify("initialized")
}

// Close ends the process this client started.
func (c *Client) Close() {
	c.Client.Close()
	if c.state != "" {
		os.RemoveAll(c.state)
	}
}
