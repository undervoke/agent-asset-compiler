package message

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/undervoke/agent-protocol-kit/session"
)

var claudePriority = map[Timing]string{Interrupt: "now", NextAction: "next", NextTurn: "later", TimingUnknown: "next"}

// submitClaude writes to the session's inbox socket. The socket answers
// nothing, so acceptance is read from the transcript. That drops the UUID of an
// inbox message but keeps its sender, which the model does not see, so the
// sender carries the message ID. A message for a running turn stays unconfirmed
// until the turn takes it.
func submitClaude(ctx context.Context, c session.Connection, r *Receipt) error {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", c.Route.Address)
	if err != nil {
		return err
	}
	defer conn.Close()
	encoder := json.NewEncoder(conn)
	if err := encoder.Encode(map[string]string{"type": "auth", "token": c.Route.Secret}); err != nil {
		return err
	}
	r.Submitted = true
	if err := encoder.Encode(map[string]any{"type": "user", "uuid": r.MessageID, "session_id": c.ID, "from": r.MessageID,
		"priority": claudePriority[r.Timing], "message": map[string]string{"role": "user", "content": r.text}}); err != nil {
		r.set(Unconfirmed, err.Error())
		return nil
	}
	r.set(Unconfirmed, "written to the inbox; the transcript does not record its delivery yet")
	poll(ctx, 3*time.Second, func() bool { recheckClaude(ctx, c, r); return r.Outcome == Accepted })
	return nil
}

// recheckClaude finds the delivery in the transcript, whose record names the
// sender. The earlier record of the enqueue has only the text, which another
// message can share, so it is no evidence for this one.
func recheckClaude(_ context.Context, c session.Connection, r *Receipt) error {
	paths, err := filepath.Glob(c.Route.Records)
	if err != nil {
		return err
	}
	for _, path := range paths {
		transcript, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for line := range bytes.Lines(transcript) {
			type origin struct{ From string }
			var record struct {
				Origin     origin
				Attachment struct{ Origin origin }
			}
			if !bytes.Contains(line, []byte(r.MessageID)) || json.Unmarshal(line, &record) != nil {
				continue
			}
			if record.Origin.From == r.MessageID || record.Attachment.Origin.From == r.MessageID {
				r.set(Accepted, "the transcript records the delivery of "+r.MessageID)
				return nil
			}
		}
	}
	return nil
}
