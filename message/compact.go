package message

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// CompactOutcome is what became of one compaction request.
type CompactOutcome string

const (
	CompactCompleted CompactOutcome = "completed"
	// CompactNothing means there was no conversation to compact, or the harness found nothing to compact.
	CompactNothing CompactOutcome = "nothing_to_compact"
	CompactFailed  CompactOutcome = "failed"
	// CompactCancelled means the command was withheld or the harness reported cancellation.
	CompactCancelled CompactOutcome = "cancelled"
	// CompactUnknown means that the wait ended before the harness settled the
	// compaction, which can still complete. Read the session again later.
	CompactUnknown CompactOutcome = "unknown"
)

// Compaction asks a worker to compact its saved conversation now. The caller
// owns the worker, which has to be idle, and its process, auth, budget,
// timeout and retries. A model call can cost, so this is asked apart from
// session.Transfer.
type Compaction struct {
	// Model names the model to write the summary, as model.List names it
	// (provider/id for Pi). Empty keeps the model the worker already uses.
	// The Cursor SDK chooses the model when the agent is opened instead.
	Model string `json:"model,omitempty"`
	// Session locates the saved conversation. The entire conversation is read,
	// including unfinished turns. A Retry selection is rejected.
	Session session.Selection `json:"session"`
}

// Compacted tells what became of one compaction request.
type Compacted struct {
	Outcome CompactOutcome `json:"outcome"`
	// Reason is the evidence for the outcome.
	Reason string `json:"reason,omitempty"`
	// Changed reports whether the session holds records it did not hold
	// before, which can happen also after a failure or a cancel.
	Changed bool `json:"changed"`
	// TransferReady reports that a new compaction is stored whose summary
	// and retained messages restore the effective context. Only then is a
	// transfer of the session ready.
	TransferReady bool `json:"transfer_ready"`
	// Compaction is the new one, when one was stored.
	Compaction *session.Compaction `json:"compaction,omitempty"`
	// Fallback reports that the harness trimmed the transcript instead of
	// letting a model summarize it.
	Fallback bool `json:"fallback,omitempty"`
	// ModelSelected reports evidence of model selection or configuration.
	ModelSelected string `json:"model_selected,omitempty"`
	// Limits are what this attempt could not guarantee.
	Limits []string `json:"limits"`
}

// CompactSignals is what the harness reported of one attempt, before the
// store is compared.
type CompactSignals struct {
	Outcome       CompactOutcome `json:"outcome"`
	Reason        string         `json:"reason,omitempty"`
	Fallback      bool           `json:"fallback,omitempty"`
	ModelSelected string         `json:"model_selected,omitempty"`
	Limits        []string       `json:"limits,omitempty"`
}

// JudgeCompaction compares the readings before and after one attempt with
// what the harness reported. The Cursor SDK adapter runs in the process that
// owns the agent, so its caller reads the session itself and passes the
// readings here.
func JudgeCompaction(before, after session.Conversation, s CompactSignals) Compacted {
	out := Compacted{Outcome: s.Outcome, Reason: s.Reason, Fallback: s.Fallback,
		ModelSelected: s.ModelSelected, Limits: append([]string{}, s.Limits...)}
	out.Compaction = newCompaction(before, after)
	out.Limits = append(out.Limits, after.Context.Missing...)
	out.Changed = out.Compaction != nil
	known := map[string]bool{}
	for _, r := range before.Records {
		known[r.ID] = true
	}
	for _, r := range after.Records {
		if !known[r.ID] {
			out.Changed = true
			break
		}
	}
	switch {
	case out.Compaction == nil:
		if s.Outcome == CompactCompleted {
			out.Limits = append(out.Limits, "the harness reported success, but the store holds no new compaction")
		}
	case after.Context.Compaction != out.Compaction.ID || after.Context.Summary != session.ReadableSummary ||
		!slices.ContainsFunc(after.Context.Records, func(r session.Record) bool {
			return r.Kind == session.SummaryRecord && r.ID == out.Compaction.ID
		}):
		out.Limits = append(out.Limits, "the new compaction does not start a readable effective context")
	default:
		out.TransferReady = len(after.Context.Missing) == 0
		for _, id := range out.Compaction.Retained {
			if !slices.ContainsFunc(after.Context.Records, func(r session.Record) bool { return r.ID == id }) {
				out.TransferReady = false
				out.Limits = append(out.Limits, "the retained record "+id+" is not in the effective context")
			}
		}
	}
	if s.Fallback {
		out.Limits = append(out.Limits, "the harness trimmed the transcript instead of letting a model summarize it")
	} else if s.Outcome == CompactCompleted || out.Compaction != nil {
		out.Limits = append(out.Limits, "the harness does not identify the model that wrote the summary")
	}
	return out
}

// newCompaction returns the last compaction that the after reading holds and
// the before reading does not.
func newCompaction(before, after session.Conversation) *session.Compaction {
	for i := len(after.Compactions) - 1; i >= 0; i-- {
		one := &after.Compactions[i]
		if !slices.ContainsFunc(before.Compactions, func(b session.Compaction) bool { return b.ID == one.ID }) {
			return one
		}
	}
	return nil
}

// CompactNow asks an idle worker to compact now and waits until the harness
// settles the attempt or ctx ends, which leaves the outcome unknown. It reads
// the session before and after, and reports what was stored apart from the
// outcome. CancelCompaction abandons an attempt that is waiting.
func (w *Worker) CompactNow(ctx context.Context, ask Compaction) (Compacted, error) {
	wait, err := w.BeginCompaction(ctx, ask)
	if err != nil {
		return Compacted{}, err
	}
	return wait()
}

// BeginCompaction registers a request before returning the function that runs
// and waits for it. The RPC decoder can preserve request order without waiting
// for stdin. Call the returned function once.
func (w *Worker) BeginCompaction(ctx context.Context, ask Compaction) (func() (Compacted, error), error) {
	row := w.supports.Find("compact_now", "request")
	if w.protocol.compactFrame == nil || row.Support != "native" && row.Support != "adapter" {
		return nil, fmt.Errorf("compact_now on %s: %s", w.surface, cmp.Or(row.Note, "not supported"))
	}
	if ask.Session.Retry != nil {
		return nil, errors.New("compaction covers the whole session; input exclusion is only available when reading or transferring")
	}
	c := &compacting{done: make(chan struct{}), modelOK: make(chan struct{}), model: ask.Model}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.compact != nil {
		return nil, errors.New("a compaction is already waiting")
	}
	w.compact = c
	return func() (Compacted, error) { return w.compactNow(ctx, ask, c) }, nil
}

func (w *Worker) compactNow(ctx context.Context, ask Compaction, c *compacting) (Compacted, error) {
	defer func() {
		w.mu.Lock()
		w.compact = nil
		w.mu.Unlock()
	}()
	before, err := w.compactionSession(ctx, ask)
	if err != nil {
		return Compacted{}, err
	}
	if len(before.Context.Records) == 0 && len(before.Compactions) == 0 {
		if len(before.Limits) != 0 {
			return Compacted{}, fmt.Errorf("cannot establish the saved conversation: %s", before.Limits[0])
		}
		return JudgeCompaction(before, before, CompactSignals{Outcome: CompactNothing, Reason: "the store holds no conversation to compact"}), nil
	}
	ask.Session.ID, ask.Session.Unfinished = before.ID, true
	return w.runCompaction(ctx, ask, c, before)
}

func (w *Worker) compactionSession(ctx context.Context, ask Compaction) (session.Conversation, error) {
	if ask.Model != "" && !w.supports.Supports("compact_now", "model") {
		return session.Conversation{}, fmt.Errorf("%s cannot select the model of a compaction", w.surface)
	}
	if ask.Session.Store.Surface.Harness() != w.surface.Harness() {
		return session.Conversation{}, fmt.Errorf("the session store does not belong to %s", w.surface)
	}
	selection := ask.Session
	selection.Unfinished = true
	selection.ID = cmp.Or(selection.ID, w.id)
	before, err := session.Read(ctx, selection)
	if errors.Is(err, session.ErrNotFound) && ask.Session.ID == "" && ask.Session.Path == "" {
		saved, listErr := selection.Store.List(ctx, 1)
		if listErr != nil {
			return session.Conversation{}, listErr
		}
		if len(saved) == 0 {
			return session.Conversation{}, nil // the store has no saved sessions
		}
	}
	if err != nil {
		return session.Conversation{}, err
	}
	if selection.ID == "" && selection.Path == "" {
		return session.Conversation{}, errors.New("select the worker's saved session by ID or path")
	}
	if !matchesSession(selection.ID, before.ID) || !matchesSession(w.id, before.ID) {
		return session.Conversation{}, fmt.Errorf("saved session %q does not match the requested worker session", before.ID)
	}
	return before, nil
}

func (w *Worker) runCompaction(ctx context.Context, ask Compaction, c *compacting, before session.Conversation) (Compacted, error) {
	if err := w.issueCompaction(ctx, ask, c); err != nil {
		select {
		case <-c.done: // closing the worker can end both the write and the attempt
		default:
			return Compacted{}, err
		}
	}
	select {
	case <-c.done:
	case <-ctx.Done():
	}
	w.mu.Lock()
	if !c.settled {
		c.finish(CompactUnknown, "the wait ended before the harness settled the compaction")
	}
	w.mu.Unlock()
	after, err := session.Read(context.WithoutCancel(ctx), ask.Session)
	if err != nil {
		return Compacted{}, err
	}
	w.mu.Lock()
	state := c.state
	w.mu.Unlock()
	return JudgeCompaction(before, after, state), nil
}

func matchesSession(expected, actual string) bool { return expected == "" || expected == actual }

// CancelCompaction asks the harness to abandon the compaction that CompactNow
// is waiting for. It writes nothing when none is waiting. The attempt then
// reports cancelled where the harness confirms the cancel.
func (w *Worker) CancelCompaction() error {
	return w.CancelCompactionContext(context.Background())
}

// CancelCompactionContext bounds the wait for stdin, using the same write order as Inject.
func (w *Worker) CancelCompactionContext(ctx context.Context) error {
	if finish := w.BeginCompactionCancel(ctx); finish != nil {
		return finish()
	}
	return nil
}

// BeginCompactionCancel marks the current attempt before returning any work
// that needs stdin. A non-nil function sends the native cancellation.
func (w *Worker) BeginCompactionCancel(ctx context.Context) func() error {
	w.mu.Lock()
	c := w.compact
	if c == nil || c.settled {
		w.mu.Unlock()
		return nil
	}
	c.cancelled = true
	if c.compactID == "" && c.modelID == "" {
		c.finish(CompactCancelled, "cancelled before the compaction command was issued")
		w.mu.Unlock()
		return nil
	}
	w.mu.Unlock()

	return func() error {
		defer func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if c.compactID == "" && !c.settled {
				c.finish(CompactCancelled, "cancelled before the compaction command was issued")
			}
		}()
		return w.writeCompactionFrame(ctx, w.protocol.compactCancel(w), func() bool {
			return w.compact == c && !c.settled && (c.compactID != "" || c.modelID != "")
		})
	}
}

// EndCompactionWait ends observation of an attempt without touching the worker
// process or assuming that its command did not run.
func (w *Worker) EndCompactionWait() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if c := w.compact; c != nil && !c.settled {
		c.finish(CompactUnknown, "the worker closed before the harness settled the compaction")
	}
}

// compacting is the state of one attempt, guarded by the mutex of the Worker.
type compacting struct {
	state     CompactSignals
	done      chan struct{}
	modelOK   chan struct{}
	model     string
	modelID   string
	compactID string
	cancelled bool
	settled   bool
}

// finish settles the attempt once.
func (c *compacting) finish(outcome CompactOutcome, reason string) {
	c.state.Outcome, c.state.Reason = outcome, reason
	c.settled = true
	close(c.done)
}

// modelAnswer handles the answer to the model selection.
func (c *compacting) modelAnswer(method, failure string, ok bool) {
	c.modelID = ""
	if ok {
		c.state.ModelSelected = fmt.Sprintf("%s accepted %q", method, c.model)
		close(c.modelOK)
		return
	}
	if !c.cancelled {
		c.finish(CompactFailed, method+": "+failure)
	}
}

// issueCompaction selects the model where one is asked for, then writes the
// native compaction command. An error means that nothing of the compaction
// was written.
func (w *Worker) issueCompaction(ctx context.Context, ask Compaction, c *compacting) error {
	if ask.Model != "" {
		id := host.UUID()
		frame, err := w.protocol.compactModel(w, id, ask.Model)
		if err != nil {
			return err
		}
		if err := w.writeCompactionFrame(ctx, frame, func() bool {
			if c.cancelled || c.settled {
				return false
			}
			c.modelID = id
			return true
		}); err != nil {
			return err
		}
		select {
		case <-c.modelOK:
		case <-c.done:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
	id := host.UUID()
	return w.writeCompactionFrame(ctx, w.protocol.compactFrame(w, id), func() bool {
		if c.cancelled || c.settled {
			return false
		}
		c.compactID = id
		return true
	})
}

func claudeCompactionModel(_ *Worker, id, model string) (any, error) {
	return map[string]any{"type": "control_request", "request_id": id,
		"request": map[string]string{"subtype": "set_model", "model": model}}, nil
}

func piCompactionModel(_ *Worker, id, name string) (any, error) {
	provider, model, ok := strings.Cut(name, "/")
	if !ok || provider == "" || model == "" {
		return nil, fmt.Errorf("Pi names a model as provider/model, not as %q", name)
	}
	return map[string]any{"type": "set_model", "id": id, "provider": provider, "modelId": model}, nil
}

func promptCompaction(w *Worker, id string) any {
	return w.protocol.frame(w, &Receipt{MessageID: id, Kind: User, Timing: NextAction, text: "/compact"})
}

func piCompaction(_ *Worker, id string) any {
	return map[string]any{"type": "compact", "id": id}
}

func cancelClaudeCompaction(_ *Worker) any {
	return map[string]any{"type": "control_request", "request_id": host.UUID(), "request": map[string]string{"subtype": "interrupt"}}
}

func cancelPiCompaction(_ *Worker) any {
	return map[string]any{"type": "abort", "id": host.UUID()}
}

// writeCompactionFrame commits issuance while holding the write turn, so an
// abort follows an issued command and a cancelled command cannot issue later.
func (w *Worker) writeCompactionFrame(ctx context.Context, frame any, start func() bool) error {
	line, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if err := w.turn(ctx); err != nil {
		return err
	}
	w.mu.Lock()
	err = context.Cause(ctx)
	started := err == nil && start()
	w.mu.Unlock()
	if !started {
		<-w.writing
		return err
	}
	written := make(chan error, 1)
	w.writeFrame(append(line, '\n'), func(n int, err error) {
		if n != 0 {
			err = nil // a partial write still needs harness evidence
		}
		written <- err
	})
	select {
	case err := <-written:
		return err
	case <-ctx.Done():
		return nil // the write may still finish
	}
}

// compactClaudeStream reads the compaction signals of Claude Code: the
// compact_result status, the synthetic answer of an empty session, and the
// result event, which ends the command after the summary is stored.
func compactClaudeStream(w *Worker, line []byte) {
	c := w.compact
	var event struct {
		Type          string
		CompactResult string `json:"compact_result"`
		CompactError  string `json:"compact_error"`
		IsError       *bool  `json:"is_error"`
		State         string
		CommandUUID   string `json:"command_uuid"`
		Message       struct{ Model string }
		Response      struct {
			Subtype   string
			RequestID string `json:"request_id"`
			Error     string
		}
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	switch {
	case event.Type == "control_response" && c.modelID != "" && event.Response.RequestID == c.modelID:
		c.modelAnswer("set_model", event.Response.Error, event.Response.Subtype == "success")
	case c.compactID == "":
		return
	case event.Type == "command_lifecycle" && event.CommandUUID == c.compactID && event.State == "cancelled":
		c.finish(CompactCancelled, "Claude Code cancelled the compact command")
	case event.CompactResult != "":
		if event.CompactResult == "success" {
			c.state.Outcome, c.state.Reason = CompactCompleted, "compact_result success"
		} else if isClaudeAbort(event.CompactError) {
			c.state.Outcome, c.state.Reason = CompactCancelled, event.CompactError
		} else {
			c.state.Outcome, c.state.Reason = CompactFailed, cmp.Or(event.CompactError, "compact_result failed")
		}
	case event.Type == "assistant" && event.Message.Model == "<synthetic>" && strings.Contains(string(line), "No messages to compact"):
		c.state.Outcome, c.state.Reason = CompactNothing, "Error: No messages to compact"
	case event.Type == "result" && event.IsError != nil:
		c.finish(cmp.Or(c.state.Outcome, CompactUnknown), cmp.Or(c.state.Reason, "the command ended without a compaction signal"))
	}
}

func isClaudeAbort(reason string) bool {
	reason = strings.ToLower(reason)
	return strings.Contains(reason, "request was aborted") || strings.Contains(reason, "request interrupted by user")
}

// compactPiRPC reads the answer to the compact request, which settles it.
func compactPiRPC(w *Worker, line []byte) {
	c := w.compact
	var response struct {
		Type, ID, Error string
		Success         bool
	}
	if json.Unmarshal(line, &response) != nil || response.Type != "response" || response.ID == "" {
		return
	}
	switch response.ID {
	case c.modelID:
		c.modelAnswer("set_model", response.Error, response.Success)
	case c.compactID:
		switch {
		case response.Success:
			c.finish(CompactCompleted, "Pi answered the compact request")
		case strings.HasPrefix(response.Error, "Nothing to compact"):
			c.finish(CompactNothing, response.Error)
		case response.Error == "Compaction cancelled":
			c.finish(CompactCancelled, response.Error)
		default:
			c.finish(CompactFailed, response.Error)
		}
	}
}
