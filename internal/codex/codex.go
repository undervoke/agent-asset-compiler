// Package codex calls the App Server of the CLI bundled with Codex Desktop.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// Desktop is the macOS application that owns interactive threads. Its own App
// Server speaks private stdio, so a caller starts another one on the same
// CODEX_HOME.
const Desktop = "/Applications/ChatGPT.app"

const Executable = Desktop + "/Contents/Resources/codex-cli/bin/codex"

// ErrRejected marks a request the App Server answered with an error. Any other
// error after a request was written leaves its outcome unknown.
var ErrRejected = errors.New("codex app-server rejected the request")

// Client is one App Server process.
type Client struct {
	Version string
	cmd     *exec.Cmd
	encoder *json.Encoder
	decoder *json.Decoder
	stdin   io.Closer
	state   string // directory to remove with the process
	next    int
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
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &Client{cmd: cmd, encoder: json.NewEncoder(stdin), decoder: json.NewDecoder(stdout), stdin: stdin}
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
	return c, c.encoder.Encode(map[string]string{"method": "initialized"})
}

// Close ends the process this client started.
func (c *Client) Close() {
	host.Stop(c.cmd, c.stdin)
	if c.state != "" {
		os.RemoveAll(c.state)
	}
}

// Call sends one request and decodes its result, skipping notifications.
func (c *Client) Call(method string, params, result any) error {
	c.next++
	if err := c.encoder.Encode(map[string]any{"id": c.next, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		var frame struct {
			ID     *int
			Method string
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := c.decoder.Decode(&frame); err != nil {
			return err
		}
		if frame.Method != "" || frame.ID == nil || *frame.ID != c.next {
			continue
		}
		if frame.Error != nil {
			return fmt.Errorf("%w: %s", ErrRejected, frame.Error.Message)
		}
		return json.Unmarshal(frame.Result, result)
	}
}
