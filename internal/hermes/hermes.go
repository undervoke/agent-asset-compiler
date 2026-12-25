// Package hermes calls the gateway that owns the sessions of a Hermes Agent
// home, through the control socket and the WebSocket that Hermes documents for
// local clients.
package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// ErrAbsent means that no gateway serves the home, so it has no open session.
var ErrAbsent = errors.New("no Hermes gateway runs for this home")

// Refusal is an answer of the gateway that it did not do what was asked. Any
// other error of a request leaves its outcome unknown.
type Refusal struct{ Reason, Message string }

func (r *Refusal) Error() string { return "the Hermes gateway refused: " + r.Message }

// Refused reports whether the gateway refused for one of the reasons, or at
// all when there are none.
func Refused(err error, reasons ...string) bool {
	refusal, ok := errors.AsType[*Refusal](err)
	return ok && (len(reasons) == 0 || slices.Contains(reasons, refusal.Reason))
}

// access lets one connection in. Its ticket is good for 30 seconds.
type access struct {
	url       string
	protocols []string // the last one carries the ticket
	pid       int
	version   string
}

// Gateway is a connection to one. It takes part in no session before Join, so
// until then it neither keeps one open nor counts as somebody who can approve,
// although Hermes has no ticket for clients that lacks the right to.
type Gateway struct {
	PID     int
	Version string // empty when only the hermes command could reach it
	conn    *websocket.Conn
	next    int
}

// patience is how long a gateway may take to let a client in, or to answer what
// needs no model.
const patience = 10 * time.Second

// Dial connects to the gateway of a home and never starts one. env is for the
// hermes command, which stands in where the control socket cannot be used.
func Dial(ctx context.Context, home string, env []string) (*Gateway, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	home, err := filepath.EvalSymlinks(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrAbsent
	} else if err != nil {
		return nil, err
	}
	in, err := fromSocket(ctx, home)
	if errors.Is(err, errUseCommand) {
		in, err = fromCommand(ctx, home, env)
	}
	if err != nil {
		return nil, err
	}
	conn, _, err := websocket.Dial(ctx, in.url, &websocket.DialOptions{Subprotocols: in.protocols})
	if err != nil {
		return nil, err
	}
	// Another server can have taken the port since. Delete with the checks of
	// controlSocket.
	if conn.Subprotocol() != in.protocols[0] {
		conn.CloseNow()
		return nil, errors.New("the server at the address of the Hermes gateway does not speak its protocol")
	}
	conn.SetReadLimit(16 << 20) // twice what the clients of Hermes take
	return &Gateway{PID: in.pid, Version: in.version, conn: conn}, nil
}

func (g *Gateway) Close() { g.conn.CloseNow() }

// Call is Await with a time limit.
func (g *Gateway) Call(ctx context.Context, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	return g.Await(ctx, method, params, result)
}

// Await sends one request and decodes its result, skipping events. When ctx
// ends before that, so does the connection.
func (g *Gateway) Await(ctx context.Context, method string, params, result any) error {
	g.next++
	request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": g.next, "method": method, "params": params})
	if err != nil {
		return err
	}
	if err := g.conn.Write(ctx, websocket.MessageText, request); err != nil {
		return err
	}
	for {
		_, raw, err := g.conn.Read(ctx)
		if err != nil {
			return err
		}
		var frame struct {
			ID     int
			Result json.RawMessage
			Error  *struct {
				Code    int
				Message string
				Data    struct{ Reason, Detail string }
			}
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			return err
		}
		switch {
		case frame.ID != g.next:
			continue
		case frame.Error == nil:
			return json.Unmarshal(frame.Result, result)
		case frame.Error.Code == -32603: // it failed at some point of the request
			return errors.New("the Hermes gateway: " + frame.Error.Message)
		case frame.Error.Data.Detail != "":
			frame.Error.Message += ": " + frame.Error.Data.Detail
		}
		return &Refusal{frame.Error.Data.Reason, frame.Error.Message}
	}
}

// Session is one that the gateway holds open.
type Session struct{ ID, Status string }

func (g *Gateway) Sessions(ctx context.Context) ([]Session, error) {
	var live struct{ Sessions []Session }
	err := g.Call(ctx, "session.active_list", struct{}{}, &live)
	return live.Sessions, err
}

// Joined is a session as it was when this connection joined it.
type Joined struct {
	Subscription string `json:"subscription_id"`
	Revision     int
	Generation   int `json:"execution_generation"`
	Running      bool
	Pending      []struct {
		Admission string `json:"admission_id"`
		Input     string `json:"input_id"`
	}
}

// ErrUnlisted does not mean that the session ended.
var ErrUnlisted = errors.New("the Hermes gateway lists no open session with this ID, and it leaves out those of hermes -z, --source tool and Kanban")

// Join takes part in a listed session, which Hermes requires for input. It does
// not touch another, because Hermes would open one that has ended again.
func (g *Gateway) Join(ctx context.Context, id string) (joined Joined, err error) {
	open, err := g.Sessions(ctx)
	if err != nil {
		return joined, err
	}
	if !slices.ContainsFunc(open, func(s Session) bool { return s.ID == id }) {
		return joined, ErrUnlisted
	}
	err = g.Call(ctx, "session.resume", map[string]any{"session_id": id, "omit_messages": true}, &joined)
	return joined, err
}

// Leave ends what Join began, also when ctx has ended. It gives no end_reason,
// with which Hermes would end a session that no other client has open.
func (g *Gateway) Leave(ctx context.Context, id string, joined Joined) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	g.Call(ctx, "session.detach", map[string]any{"session_id": id, "subscription_id": joined.Subscription}, &struct{}{})
}

// servers returns the homes whose gateway can serve this one: its own and, for
// a named profile, the one above, whose gateway can serve several.
func servers(home string) []string {
	name, profiles := filepath.Base(home), filepath.Dir(home)
	if filepath.Base(profiles) != "profiles" || strings.HasPrefix(name, ".") {
		return []string{home}
	}
	return []string{home, filepath.Dir(profiles)}
}

// errUseCommand means that the control socket cannot be used here, which the
// hermes command may still know how to.
var errUseCommand = errors.New("the control socket of Hermes cannot be used")

func fromCommand(ctx context.Context, home string, env []string) (in access, err error) {
	cmd := exec.CommandContext(ctx, "hermes", "gateway", "attach", "--json")
	cmd.Env = append(append(os.Environ(), env...), "HERMES_HOME="+home)
	// A launcher script that is killed leaves the real command running, which
	// keeps the output open.
	cmd.WaitDelay = 100 * time.Millisecond
	output, failed := cmd.Output() // it also prints an answer when it fails
	var answer struct {
		State, Message, URL string
		Protocols           []string
	}
	switch err := json.Unmarshal(output, &answer); {
	case err != nil:
		return in, fmt.Errorf("hermes gateway attach: %w", errors.Join(failed, err))
	case answer.State == "absent":
		return in, ErrAbsent
	case answer.URL == "" || len(answer.Protocols) == 0:
		return in, fmt.Errorf("hermes gateway attach: %s", answer.Message)
	}
	var process struct{ PID int }
	for _, at := range servers(home) {
		if raw, err := os.ReadFile(filepath.Join(at, "gateway.pid")); err == nil && process.PID == 0 {
			json.Unmarshal(raw, &process)
		}
	}
	return access{url: answer.URL, protocols: answer.Protocols, pid: process.PID}, nil
}
