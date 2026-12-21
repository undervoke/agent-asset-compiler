//go:build compat

package compat

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// sender delivers one message with one timing through the production path.
type sender func(message.Timing, message.Kind, string) message.Receipt

// busy drives one session through an idle start and a running tool, and checks
// where each message reaches the model.
func busy(r *rig, send sender, first, during, after message.Kind) {
	r.t.Helper()
	if receipt := send(message.NextAction, first, "IDLE-1"); receipt.Wake.Outcome != message.WakeImplicit {
		r.t.Fatalf("wake: %+v", receipt.Wake)
	}
	if !r.m.has(0, "IDLE-1") {
		r.t.Fatal("the idle session did not start with the message")
	}
	r.wait("the tool", func() bool { return r.exists("started") })
	expected := message.Accepted
	if r.silent {
		expected = message.Unconfirmed
	}
	if receipt := send(message.NextAction, during, "ACTION-2"); receipt.Outcome != expected {
		r.t.Fatalf("during a turn: %+v", receipt)
	}
	if after != "" {
		send(message.NextTurn, after, "TURN-3")
	}
	r.release()
	r.t.Log(r.m.around(0, "IDLE-1"))
	r.t.Log(r.m.around(1, "ACTION-2"))
	if !r.m.has(1, "ACTION-2") {
		r.t.Fatal("the message missed the next model request of the turn")
	}
	if after != "" {
		if r.m.has(1, "TURN-3") || !r.m.has(2, "TURN-3") {
			r.t.Fatal("the message did not wait for the turn to end")
		}
		r.t.Log(r.m.around(2, "TURN-3"))
	}
	r.confirm(message.WakeImplicit)
}

// interactive sends through a session's route.
func (r *rig) interactive(id session.Identity) sender {
	c := r.connect(id)
	r.t.Logf("version %s", c.Version)
	return r.through(c, c)
}

// through sends over one route and rechecks over another.
func (r *rig) through(out, back session.Connection) sender {
	all := out.Capabilities
	return func(timing message.Timing, kind message.Kind, text string) message.Receipt {
		r.t.Helper()
		out.Capabilities = only(all, timing)
		receipt, err := message.Inject(context.Background(), out, message.Message{Kind: kind, Text: text})
		return r.sent(receipt, err, func(stored message.Receipt) message.Receipt {
			stored, _ = message.Recheck(context.Background(), back, stored)
			return stored
		})
	}
}

// lost sends a message whose evidence does not come back, and finds it later.
func (r *rig) lost(c session.Connection, kind message.Kind, text string, wake message.WakeOutcome) message.Receipt {
	r.t.Helper()
	receipt := r.through(r.lossy(c), c)(message.NextTurn, kind, text)
	if receipt.Outcome != message.Unconfirmed || receipt.Wake.Outcome != message.WakeNotAttempted {
		r.t.Fatalf("without evidence: %+v", receipt)
	}
	r.confirm(wake)
	return receipt
}

// lossy returns the connection with a route that carries a message there but
// no evidence back.
func (r *rig) lossy(c session.Connection) session.Connection {
	switch c.Surface {
	case session.AntigravityCLI:
		c.Route.Records = ""
	case session.CodexDesktop:
		script := r.write("lossy", "#!/bin/sh\n"+codex.Executable+` "$@" | { awk '/queuedSubmission/ { exit } { print; fflush() }'; pkill -P $$; }`+"\n")
		os.Chmod(script, 0o700)
		c.Route.Executable = script
	case session.OpenCode:
		c.Route.Address = "http://" + r.hangUp("tcp", "127.0.0.1:0", strings.TrimPrefix(c.Route.Address, "http://"))
	default:
		c.Route.Address = r.hangUp("unix", filepath.Join(r.home, "lossy.sock"), c.Route.Address)
	}
	return c
}

// hangUp forwards one connection until its answer starts.
func (r *rig) hangUp(network, address, target string) string {
	listener, err := net.Listen(network, address)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { listener.Close() })
	go func() {
		in, err := listener.Accept()
		if err != nil {
			return
		}
		defer in.Close()
		out, err := net.Dial(network, target)
		if err != nil {
			return
		}
		defer out.Close()
		go io.Copy(out, in)
		out.Read(make([]byte, 1))
	}()
	return listener.Addr().String()
}

// worker sends through a worker's stdin. What the output does not settle in
// time stays unknown until later.
func worker(r *rig, surface session.Surface, w *message.Worker) sender {
	all, err := surface.Capabilities("")
	if err != nil {
		r.t.Fatal(err)
	}
	return func(timing message.Timing, kind message.Kind, text string) message.Receipt {
		r.t.Helper()
		w.Restrict(only(all, timing))
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		receipt, err := w.Inject(ctx, message.Message{Kind: kind, Text: text})
		return r.sent(receipt, err, w.Recheck)
	}
}

// sent keeps an unconfirmed receipt for confirm, stored as a caller would.
func (r *rig) sent(receipt message.Receipt, err error, recheck func(message.Receipt) message.Receipt) message.Receipt {
	r.t.Helper()
	if err != nil || receipt.Outcome == message.Rejected {
		r.t.Fatalf("receipt: %+v %v", receipt, err)
	}
	r.t.Logf("receipt: %+v", receipt)
	if receipt.Outcome == message.Unconfirmed {
		var stored message.Receipt
		encoded, _ := json.Marshal(receipt)
		json.Unmarshal(encoded, &stored)
		r.later = append(r.later, func() message.Receipt { stored = recheck(stored); return stored })
	}
	return receipt
}

// confirm waits until Recheck accepts every message still unconfirmed.
func (r *rig) confirm(wake message.WakeOutcome) {
	r.t.Helper()
	for _, recheck := range r.later {
		var receipt message.Receipt
		r.wait("later evidence", func() bool { receipt = recheck(); return receipt.Outcome == message.Accepted })
		r.t.Logf("recheck: %+v", receipt)
		if receipt.Wake.Outcome != wake {
			r.t.Fatalf("wake: %+v", receipt.Wake)
		}
	}
	r.later = nil
}

func TestClaudeStreamInject(t *testing.T) {
	r := claudeRig(t)
	hold := make(chan struct{})
	r.m.script = []reply{claudeBlock(r), {Text: "one"}, {Text: "two", Hold: hold}}
	send := worker(r, session.ClaudeStreamJSON, claudeStream(r))
	busy(r, send, message.User, message.Synthetic, message.Synthetic)
	send(message.Interrupt, message.User, "NOW-4")
	if !r.m.has(3, "NOW-4") || !r.m.wasAborted(2) {
		t.Fatal("interrupt did not abandon the running request")
	}
}

func TestClaudeInteractiveInject(t *testing.T) {
	r := claudeRig(t)
	r.silent = true
	hold := make(chan struct{})
	r.m.script = []reply{claudeBlock(r), {Text: "one"}, {Text: "two", Hold: hold}}
	id := "6f1f1a52-0000-4000-8000-000000000001"
	r.terminal("claude", "--session-id", id)
	send := r.interactive(session.Identity{Harness: "claude-code", ID: id})
	busy(r, send, message.Synthetic, message.Synthetic, message.Synthetic)
	send(message.Interrupt, message.Synthetic, "NOW-4")
	if !r.m.has(3, "NOW-4") || !r.m.wasAborted(2) {
		t.Fatal("interrupt did not abandon the running request")
	}
	r.confirm(message.WakeImplicit)
}

func TestPiInteractiveInject(t *testing.T) {
	r := piRig(t)
	r.m.script = []reply{piBlock(r), {Text: "one"}, {Text: "two"}}
	r.write(".pi/agent/extensions/apk-receiver.ts", message.PiReceiver)
	id := session.Identity{Harness: "pi", ID: "6f1f1a52-0000-4000-8000-000000000002"}
	r.terminal("pi", "--session-id", id.ID)
	busy(r, r.interactive(id), message.User, message.Synthetic, message.User)
	r.lost(r.connect(id), message.Synthetic, "LOST-4", message.WakeImplicit)
	if !r.m.has(3, "LOST-4") {
		t.Fatal("a synthetic message did not start the idle session")
	}
}

func TestPiRPCInject(t *testing.T) {
	r := piRig(t)
	r.m.script = []reply{piBlock(r), {Text: "one"}, {Text: "two"}}
	busy(r, worker(r, session.PiRPC, piRPC(r)), message.User, message.User, message.User)
}

func TestOpenCodeInject(t *testing.T) {
	r := openCodeRig(t)
	r.m.script = []reply{openCodeBlock(r), {Text: "one"}, {Text: "two"}}
	id := startOpenCode(r)
	busy(r, r.interactive(id), message.User, message.Synthetic, message.User)
	r.lost(r.connect(id), message.Synthetic, "LOST-4", message.WakeImplicit)
	if !r.m.has(3, "LOST-4") {
		t.Fatal("a synthetic message did not start the idle session")
	}
}

func TestAntigravityACPInject(t *testing.T) {
	r := agyRig(t)
	r.silent = true
	r.m.script = []reply{agyBlock(r), {Text: "one"}, {Text: "two"}}
	busy(r, worker(r, session.AntigravityACP, agyACP(r)), message.User, message.User, "")
}

func TestAntigravityInteractiveInject(t *testing.T) {
	r := agyRig(t)
	r.m.script = []reply{{Text: "zero"}, agyBlock(r), {Text: "one"}, {Text: "two"}}
	id := agyTerminal(r)
	r.m.drop(1)
	busy(r, r.interactive(id), message.Synthetic, message.Synthetic, "")
	r.lost(r.connect(id), message.Synthetic, "LOST-3", message.WakeImplicit)
}

func TestCodexQueue(t *testing.T) {
	r := codexRig(t)
	c := r.connect(startCodex(r))
	// Waking opens the user's own Codex Desktop, so this run drops that row.
	kept := c.Capabilities[:0]
	for _, row := range c.Capabilities {
		if row.Protocol != "wake" {
			kept = append(kept, row)
		}
	}
	c.Capabilities = kept
	receipt := r.mustAccept(message.Inject(context.Background(), c, message.Message{Kind: message.User, Text: "TURN-1"}))
	if receipt.Wake.Outcome != message.WakeNotAttempted {
		t.Fatalf("wake: %+v", receipt.Wake)
	}
	receipt = r.lost(c, message.User, "LOST-2", message.WakeNotAttempted)

	// Desktop would start the queued input; a second App Server stands in.
	client, err := codex.Start(context.Background(), c.Route.Executable, c.Route.Env)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var ignored struct{}
	if err := client.Call("thread/resume", map[string]any{"threadId": c.ID}, &ignored); err != nil {
		t.Fatal(err)
	}
	if !r.m.has(1, "TURN-1") {
		t.Fatal("the queued message did not reach the model")
	}
	r.wait("the turn to record the message", func() bool {
		after, err := message.Recheck(context.Background(), c, receipt)
		return err == nil && after.Outcome == message.Accepted && strings.HasPrefix(after.Evidence, "a turn")
	})
}
