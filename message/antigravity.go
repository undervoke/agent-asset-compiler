package message

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/session"
)

// submitAntigravity sends through the AgentAPI. Its success is no evidence: it
// answers the same for a conversation that does not exist. Acceptance is the
// record the conversation keeps of each message. The AgentAPI does not tell the
// record's ID, but the record keeps the title, which neither the model nor the
// terminal shows, so the title carries the message ID.
func submitAntigravity(ctx context.Context, c session.Connection, r *Receipt) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Route.Executable, "agentapi", "send-message", "--title="+r.MessageID, c.ID, r.text)
	cmd.Env = append(os.Environ(), c.Route.Env...)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return err
	}
	r.Submitted = true
	r.set(Unconfirmed, "the conversation has no record of the message yet")
	if err != nil {
		r.set(Unconfirmed, strings.TrimSpace(string(output)))
	}
	poll(ctx, 2*time.Second, func() bool { recheckAntigravity(ctx, c, r); return r.Outcome == Accepted })
	return nil
}

// recheckAntigravity finds the record whose title names the message.
func recheckAntigravity(_ context.Context, c session.Connection, r *Receipt) error {
	paths, err := filepath.Glob(c.Route.Records)
	if err != nil {
		return err
	}
	for _, path := range paths {
		var record struct {
			ID            string
			RenderDetails struct {
				MessageTitle string `json:"messageTitle"`
			} `json:"renderDetails"`
		}
		raw, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(raw, &record) != nil || record.RenderDetails.MessageTitle != r.MessageID {
			continue
		}
		r.NativeID = record.ID
		r.set(Accepted, "the conversation recorded "+r.MessageID+" as message "+record.ID)
		return nil
	}
	return nil
}
