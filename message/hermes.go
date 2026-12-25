package message

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/undervoke/agent-protocol-kit/internal/hermes"
	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// joinHermes connects to the gateway and takes part in the session. An error
// means that the session got nothing.
func joinHermes(ctx context.Context, c session.Connection) (gateway *hermes.Gateway, joined hermes.Joined, leave func(), err error) {
	gateway, err = hermes.Dial(ctx, c.Route.Address, c.Route.Env)
	if err != nil {
		return nil, joined, nil, err
	}
	joined, err = gateway.Join(ctx, c.ID)
	if err != nil {
		gateway.Close()
		if errors.Is(err, hermes.ErrUnlisted) { // since Connect
			err = fmt.Errorf("%w: %w", ErrNotConnectable, err)
		}
		return nil, joined, nil, err
	}
	return gateway, joined, func() {
		gateway.Leave(ctx, c.ID, joined)
		gateway.Close()
	}, nil
}

// submitHermes queues the message, which the gateway stores, and then moves it
// into the running turn. session.steer takes one step instead of two, but the
// gateway loses its text when the turn ends without another model call (1.1.0).
func submitHermes(ctx context.Context, c session.Connection, r *Receipt) error {
	gateway, _, leave, err := joinHermes(ctx, c)
	if err != nil {
		return err
	}
	defer leave()
	var admitted struct {
		ID string `json:"admission_id"`
	}
	err = gateway.Call(ctx, "prompt.submit", map[string]any{"session_id": c.ID, "text": r.text, "submission_id": r.MessageID, "queued": true}, &admitted)
	r.Submitted = true
	switch {
	case hermes.Refused(err):
		r.set(Rejected, err.Error())
		return nil
	case err != nil:
		r.set(Unconfirmed, err.Error())
		return nil
	case admitted.ID == "":
		r.set(Rejected, "the gateway took the text as the end of a voice chat")
		return nil
	}
	r.NativeID = admitted.ID
	r.set(Accepted, "the gateway admitted "+admitted.ID)
	if r.Timing != NextTurn {
		// Without a turn to move it into, the message keeps its place in the queue.
		gateway.Call(ctx, "prompt.steer_queued", map[string]any{"session_id": c.ID, "admission_id": admitted.ID}, &struct{}{})
	}
	return nil
}

// recheckHermes finds the message in the conversation, or else in the queue.
func recheckHermes(ctx context.Context, c session.Connection, r *Receipt) error {
	gateway, err := hermes.Dial(ctx, c.Route.Address, c.Route.Env)
	if err != nil {
		return err
	}
	defer gateway.Close()
	var page struct {
		Rows []struct {
			Metadata struct {
				Submission string   `json:"submission_id"`
				Merged     []string `json:"submission_ids"` // when several became one turn
			} `json:"display_metadata"`
		}
	}
	// Without an order the page starts at the oldest row.
	if err := gateway.Call(ctx, "session.transcript", map[string]any{"session_id": c.ID, "order": "latest", "limit": 500}, &page); err != nil {
		return err
	}
	for _, row := range page.Rows {
		if row.Metadata.Submission == r.MessageID || slices.Contains(row.Metadata.Merged, r.MessageID) {
			r.set(Accepted, "the conversation holds "+r.MessageID)
			return nil
		}
	}
	joined, err := gateway.Join(ctx, c.ID)
	if errors.Is(err, hermes.ErrUnlisted) { // so nothing tells about its queue
		return nil
	} else if err != nil {
		return err
	}
	defer gateway.Leave(ctx, c.ID, joined)
	for _, waiting := range joined.Pending {
		if waiting.Input == r.MessageID {
			r.NativeID = waiting.Admission
			r.set(Accepted, "the gateway admitted "+waiting.Admission)
		}
	}
	return nil
}

func compactHermes(ctx context.Context, c session.Connection) (IdleCompacted, error) {
	gateway, joined, leave, err := joinHermes(ctx, c)
	if err != nil {
		return IdleCompacted{}, err
	}
	defer leave()
	if joined.Running || len(joined.Pending) > 0 {
		return IdleCompacted{CompactRefused, "the session has a turn to run"}, nil
	}
	var done struct {
		Summary struct {
			Headline, Note string
			Noop           bool
			Aborted        bool
			Grows          bool `json:"refused_would_grow"`
		}
	}
	// The gateway compares both numbers, so a turn that started meanwhile wins.
	err = gateway.Await(ctx, "session.mutate", map[string]any{"session_id": c.ID, "request_id": host.UUID(), "operation": "compress",
		"payload": struct{}{}, "expected_revision": joined.Revision, "expected_generation": joined.Generation}, &done)
	reason := cmp.Or(done.Summary.Headline, done.Summary.Note)
	switch {
	case hermes.Refused(err, "session_busy", "revision_conflict", "stale_generation"):
		return IdleCompacted{CompactRefused, err.Error()}, nil
	case hermes.Refused(err):
		return IdleCompacted{CompactFailed, err.Error()}, nil
	case err != nil && ctx.Err() != nil:
		return IdleCompacted{CompactUnknown, waitEnded}, nil
	case err != nil:
		return IdleCompacted{CompactUnknown, err.Error()}, nil
	case done.Summary.Aborted:
		return IdleCompacted{CompactFailed, reason}, nil
	case done.Summary.Noop || done.Summary.Grows:
		return IdleCompacted{CompactNothing, reason}, nil
	}
	return IdleCompacted{CompactCompleted, reason}, nil
}
