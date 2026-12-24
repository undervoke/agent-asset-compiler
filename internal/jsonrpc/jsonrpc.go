// Package jsonrpc calls a harness that answers requests on its standard streams.
package jsonrpc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// ErrRejected marks a request the harness answered with an error. Any other
// error after a request was written leaves its outcome unknown.
var ErrRejected = errors.New("the harness rejected the request")

// Client is one process.
type Client struct {
	cmd     *exec.Cmd
	stdin   io.Closer
	encoder *json.Encoder
	decoder *json.Decoder
	version string
	next    int
}

type request struct {
	Version string `json:"jsonrpc,omitempty"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Start starts the process. version goes with each request, except to a harness
// that wants none.
func Start(cmd *exec.Cmd, version string) (*Client, error) {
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
	return &Client{cmd: cmd, stdin: stdin, encoder: json.NewEncoder(stdin), decoder: json.NewDecoder(stdout), version: version}, nil
}

// Close ends the process.
func (c *Client) Close() { host.Stop(c.cmd, c.stdin) }

// Notify sends what the harness does not answer.
func (c *Client) Notify(method string) error {
	return c.encoder.Encode(request{Version: c.version, Method: method})
}

// Call sends one request and decodes its result, skipping notifications.
func (c *Client) Call(method string, params, result any) error {
	c.next++
	if err := c.encoder.Encode(request{c.version, c.next, method, params}); err != nil {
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
