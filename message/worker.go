package message

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/undervoke/agent-protocol-kit/session"
)

// Worker injects messages into a worker the caller launched. The caller owns
// the process and its streams, and passes every stdout line to Observe. Each
// message is one Write to stdin.
type Worker struct {
	surface  session.Surface
	id       string
	stdin    io.Writer
	supports session.Capabilities
	protocol workerProtocol

	writing sync.Mutex // keeps the order of pending that of stdin
	mu      sync.Mutex
	pending []*pending          // submitted messages the worker may still report on
	left    map[string]*pending // messages whose Inject returned before their fate was known
}

type pending struct {
	receipt *Receipt
	decided chan struct{} // closed once the receipt is no longer unconfirmed
	alone   bool          // it was written while no other message was pending
}

// workerProtocol frames a message for one worker and reads evidence from its
// output.
type workerProtocol struct {
	frame   func(w *Worker, r *Receipt) any
	observe func(w *Worker, line []byte)
}

var protocols = map[session.Surface]workerProtocol{
	session.ClaudeStreamJSON: {frameClaudeStream, observeClaudeStream},
	session.AntigravityACP:   {frameACP, observeACP},
	session.PiRPC:            {framePiRPC, observePiRPC},
}

// NewWorker wraps the stdin of a running worker. version is the harness
// version, or "" when the caller does not know it.
func NewWorker(surface session.Surface, version, sessionID string, stdin io.Writer) (*Worker, error) {
	protocol, ok := protocols[surface]
	if !ok {
		return nil, fmt.Errorf("%q is not a worker driven through standard streams", surface)
	}
	supports, err := surface.Capabilities(version)
	return &Worker{surface: surface, id: sessionID, stdin: stdin, supports: supports, protocol: protocol, left: map[string]*pending{}}, err
}

// Restrict replaces the capabilities Inject chooses from.
func (w *Worker) Restrict(supports session.Capabilities) { w.supports = supports }

// Inject writes one message and waits until the worker's output settles its
// fate or ctx ends, which leaves the outcome unknown until Recheck. An ACP
// worker reports on a message sent during a turn only when that turn ends.
func (w *Worker) Inject(ctx context.Context, m Message) (Receipt, error) {
	r, err := prepare(w.surface, w.supports, m)
	if err != nil {
		return Receipt{}, err
	}
	r.NativeID = r.MessageID
	p := &pending{receipt: &r, decided: make(chan struct{})}
	if err := w.write(p); err != nil {
		return Receipt{}, err
	}
	select {
	case <-p.decided:
	case <-ctx.Done():
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if r.Outcome == Unconfirmed {
		w.left[r.MessageID] = p
	}
	return r.woken(w.supports), nil
}

// write submits the message. An error means that no byte of it was sent.
func (w *Worker) write(p *pending) error {
	w.writing.Lock()
	defer w.writing.Unlock()
	frame, err := json.Marshal(w.protocol.frame(w, p.receipt))
	if err != nil {
		return err
	}
	w.mu.Lock()
	alone := len(w.pending) == 0
	w.pending = append(w.pending, p)
	p.receipt.Submitted = true
	p.receipt.Evidence = "written to stdin; no evidence in the output yet"
	w.mu.Unlock()
	n, err := w.stdin.Write(append(frame, '\n'))
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case err == nil:
		p.alone = alone
	case n == 0:
		w.forget(p)
		return err
	default:
		p.receipt.Evidence = err.Error()
	}
	return nil
}

// Recheck returns what the output has said since Inject left a receipt
// unconfirmed. It never sends.
func (w *Worker) Recheck(r Receipt) Receipt {
	w.mu.Lock()
	defer w.mu.Unlock()
	p := w.left[r.MessageID]
	if p == nil {
		return r
	}
	if p.receipt.Outcome != Unconfirmed {
		delete(w.left, r.MessageID)
	}
	return p.receipt.woken(w.supports)
}

// Observe reads one line of the worker's stdout.
func (w *Worker) Observe(line []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.protocol.observe(w, line)
}

// decide settles a pending message once.
func (p *pending) decide(outcome Outcome, evidence string) {
	select {
	case <-p.decided:
	default:
		p.receipt.set(outcome, evidence)
		close(p.decided)
	}
}

func (w *Worker) find(id string) *pending {
	for _, p := range w.pending {
		if p.receipt.MessageID == id {
			return p
		}
	}
	return nil
}

// forget drops a message that later output says nothing about.
func (w *Worker) forget(p *pending) {
	w.pending = slices.DeleteFunc(w.pending, func(o *pending) bool { return o == p })
}

// Claude Code reports each stdin message by its UUID as command_lifecycle, and
// replays it when launched with --replay-user-messages.
func frameClaudeStream(w *Worker, r *Receipt) any {
	return map[string]any{"type": "user", "uuid": r.MessageID, "session_id": w.id, "priority": claudePriority[r.Timing],
		"isSynthetic": r.Kind == Synthetic, "message": map[string]string{"role": "user", "content": r.text}}
}

func observeClaudeStream(w *Worker, line []byte) {
	var event struct {
		Type, UUID, State string
		CommandUUID       string `json:"command_uuid"`
		IsReplay          bool   `json:"isReplay"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	id := ""
	switch {
	case event.Type == "command_lifecycle":
		id = event.CommandUUID
	case event.Type == "user" && event.IsReplay:
		id = event.UUID
	}
	p := w.find(id)
	if p == nil {
		return
	}
	outcome := Accepted
	if event.State == "cancelled" {
		outcome = Rejected
	}
	p.decide(outcome, "the worker reported "+event.Type+" "+event.State+" for "+id)
	w.forget(p)
}

// Pi answers each prompt request by its ID once it is accepted or refused.
func framePiRPC(_ *Worker, r *Receipt) any {
	return map[string]any{"type": "prompt", "id": r.MessageID, "message": r.text, "streamingBehavior": piDelivery[r.Timing]}
}

func observePiRPC(w *Worker, line []byte) {
	var response struct {
		Type, ID, Error string
		Success         bool
		Data            struct{ Disposition string }
	}
	if json.Unmarshal(line, &response) != nil || response.Type != "response" {
		return
	}
	p := w.find(response.ID)
	if p == nil {
		return
	}
	if response.Success {
		p.decide(Accepted, "Pi answered the request: "+response.Data.Disposition)
	} else {
		p.decide(Rejected, response.Error)
	}
	w.forget(p)
}

// frameACP sends session/prompt under the message ID, so the caller recognizes
// the turn's response. A prompt sent during a turn takes the turn over: the
// earlier request returns end_turn at once and this one returns at the end.
func frameACP(w *Worker, r *Receipt) any {
	return map[string]any{"jsonrpc": "2.0", "id": r.MessageID, "method": "session/prompt",
		"params": map[string]any{"sessionId": w.id, "prompt": []any{map[string]string{"type": "text", "text": r.text}}}}
}

func observeACP(w *Worker, line []byte) {
	var frame struct {
		ID     json.RawMessage
		Method string
		Error  *struct{ Message string }
		Params struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				SessionUpdate string `json:"sessionUpdate"`
			}
		}
	}
	if json.Unmarshal(line, &frame) != nil {
		return
	}
	if frame.Method != "" {
		if frame.Params.SessionID == w.id {
			w.working(frame.Params.Update.SessionUpdate)
		}
		return
	}
	p := w.find(string(bytes.Trim(frame.ID, `"`)))
	if p == nil {
		return
	}
	if frame.Error != nil {
		p.decide(Rejected, frame.Error.Message)
	} else {
		p.decide(Accepted, "the prompt request returned")
	}
	w.forget(p)
}

// working takes an update of the session as evidence for its prompt. Updates
// do not name the prompt, so they count only if the session was idle before it
// and has no other prompt since. Otherwise they may belong to the turn that
// the prompt was sent into, and only the prompt's own response settles it.
func (w *Worker) working(update string) {
	if len(w.pending) != 1 || !w.pending[0].alone {
		return
	}
	switch update {
	case "agent_message_chunk", "agent_thought_chunk", "tool_call":
		w.pending[0].decide(Accepted, "the turn it started is running")
	}
}
