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

	writing chan struct{} // full while a message is written, which keeps the order of pending that of stdin
	mu      sync.Mutex
	pending []*pending          // submitted messages the worker may still report on
	left    map[string]*pending // messages whose Inject returned before their fate was known
	compact *compacting         // the compaction that CompactNow waits for
}

type pending struct {
	receipt *Receipt
	settle  func()        // ends the wait of Inject, which has nothing more to wait for
	settled chan struct{} // closed by settle
	unsent  error         // why nothing of the message was written
	first   bool          // no other message was pending before it
	written bool
}

// workerProtocol frames a message for one worker and reads evidence from its
// output.
type workerProtocol struct {
	frame         func(w *Worker, r *Receipt) any
	observe       func(w *Worker, line []byte)
	compact       func(w *Worker, line []byte) // reads the signals of a compaction, while one waits
	compactCancel func(w *Worker) any
	// compactModel and compactFrame build the native requests for one attempt.
	compactModel func(w *Worker, id, model string) (any, error)
	compactFrame func(w *Worker, id string) any
}

var protocols = map[session.Surface]workerProtocol{
	session.ClaudeStreamJSON: {
		frame:         frameClaudeStream,
		observe:       observeClaudeStream,
		compact:       compactClaudeStream,
		compactCancel: cancelClaudeCompaction,
		compactModel:  claudeCompactionModel,
		compactFrame:  promptCompaction,
	},
	session.AntigravityACP: acp,
	session.GrokACP:        acp,
	session.PiRPC: {
		frame:         framePiRPC,
		observe:       observePiRPC,
		compact:       compactPiRPC,
		compactCancel: cancelPiCompaction,
		compactModel:  piCompactionModel,
		compactFrame:  piCompaction,
	},
}

var acp = workerProtocol{frame: frameACP, observe: observeACP}

// NewWorker wraps the stdin of a running worker. version is the harness
// version, or "" when the caller does not know it.
func NewWorker(surface session.Surface, version, sessionID string, stdin io.Writer) (*Worker, error) {
	protocol, ok := protocols[surface]
	if !ok {
		return nil, fmt.Errorf("%q is not a worker driven through standard streams", surface)
	}
	supports, err := surface.Capabilities(version)
	return &Worker{surface: surface, id: sessionID, stdin: stdin, supports: supports, protocol: protocol,
		writing: make(chan struct{}, 1), left: map[string]*pending{}}, err
}

// Restrict replaces the capabilities Inject chooses from.
func (w *Worker) Restrict(supports session.Capabilities) { w.supports = supports }

// Inject writes one message and waits until the worker's output settles its
// fate or ctx ends, which leaves the outcome unknown until Recheck. An ACP
// worker reports on a message sent during a turn only when the turn that
// answers it ends.
//
// Nothing is written once ctx has ended, which is then the error. A write that
// has begun cannot be taken back: stdin may finish it after ctx ended and
// Inject returned, and later messages wait for that.
func (w *Worker) Inject(ctx context.Context, m Message) (Receipt, error) {
	r, err := prepare(w.supports, m)
	if err != nil {
		return Receipt{}, err
	}
	r.NativeID = r.MessageID
	frame, err := json.Marshal(w.protocol.frame(w, &r))
	if err != nil {
		return Receipt{}, err
	}
	if err := w.turn(ctx); err != nil {
		return Receipt{}, err
	}
	p := w.submit(&r)
	w.writeFrame(append(frame, '\n'), func(n int, err error) { w.wroteMessage(p, n, err) })
	select {
	case <-p.settled:
	case <-ctx.Done():
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if p.unsent != nil {
		return Receipt{}, p.unsent
	}
	if r.Outcome == Unconfirmed {
		w.left[r.MessageID] = p
	}
	return r.woken(w.supports), nil
}

// turn waits until no other message is being written.
func (w *Worker) turn(ctx context.Context) error {
	select {
	case w.writing <- struct{}{}:
		if ctx.Err() == nil {
			return nil
		}
		<-w.writing
	case <-ctx.Done():
	}
	return context.Cause(ctx)
}

// submit expects evidence of the message, which can come before its write
// returns.
func (w *Worker) submit(r *Receipt) *pending {
	p := &pending{receipt: r, settled: make(chan struct{})}
	p.settle = sync.OnceFunc(func() { close(p.settled) })
	r.Submitted, r.Evidence = true, "handed to stdin, which has not taken it whole"
	w.mu.Lock()
	defer w.mu.Unlock()
	p.first = len(w.pending) == 0
	w.pending = append(w.pending, p)
	return p
}

// writeFrame hands the frame to stdin and releases the turn when the write finishes.
// A caller can stop waiting without letting the next frame overtake this one.
func (w *Worker) writeFrame(frame []byte, written func(int, error)) {
	go func() {
		defer func() { <-w.writing }()
		n, err := w.stdin.Write(frame)
		written(n, err)
	}()
}

// wroteMessage records whether stdin took the message. After a partial write,
// only later output can tell what became of it.
func (w *Worker) wroteMessage(p *pending, n int, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case err == nil:
		p.written = true
		p.note("written to stdin; no evidence in the output yet")
		return
	case n == 0:
		p.unsent, p.receipt.Submitted = err, false
		w.forget(p)
	}
	p.note(err.Error())
	p.settle()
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
	if w.compact != nil && !w.compact.settled && w.protocol.compact != nil {
		w.protocol.compact(w, line)
	}
}

// decide sets the outcome of a message once.
func (p *pending) decide(outcome Outcome, evidence string) {
	if p.receipt.Outcome == Unconfirmed {
		p.receipt.set(outcome, evidence)
	}
	p.settle()
}

// note says why the outcome is not known yet.
func (p *pending) note(evidence string) {
	if p.receipt.Outcome == Unconfirmed {
		p.receipt.Evidence = evidence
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
		"message": map[string]string{"role": "user", "content": r.text}}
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
// the turn's response. On Antigravity a prompt sent during a turn takes the turn
// over: the earlier request returns end_turn at once and this one returns at the
// end. Grok Build runs it as a turn of its own afterwards.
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
	if len(w.pending) != 1 || !w.pending[0].first || !w.pending[0].written {
		return
	}
	switch update {
	case "agent_message_chunk", "agent_thought_chunk", "tool_call":
		w.pending[0].decide(Accepted, "the turn it started is running")
	}
}
