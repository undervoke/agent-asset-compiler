package message

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/internal/jsonrpc"
	"github.com/undervoke/agent-protocol-kit/session"
)

// submitCodex adds the message to the thread's stored queue. Desktop owns the
// running thread, so only Desktop can start it, and it must be asked to.
func submitCodex(ctx context.Context, c session.Connection, r *Receipt) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client, err := codex.Start(ctx, c.Route.Executable, c.Route.Env)
	if err != nil {
		return err
	}
	defer client.Close()
	var added struct {
		QueuedSubmission queuedCodex `json:"queuedSubmission"`
	}
	r.Submitted = true
	err = client.Call("thread/queue/add", map[string]any{"threadId": c.ID, "clientUserMessageId": r.MessageID,
		"input": []any{map[string]any{"type": "text", "text": r.text, "text_elements": []any{}}}}, &added)
	switch {
	case errors.Is(err, jsonrpc.ErrRejected):
		r.set(Rejected, err.Error())
		return nil
	case err != nil:
		r.set(Unconfirmed, err.Error())
		return nil
	// Delete when the App Server no longer names the submission it queued.
	case added.QueuedSubmission.ID == "" || added.QueuedSubmission.MessageID != r.MessageID:
		r.set(Unconfirmed, "the App Server did not name the message it queued")
		return nil
	}
	r.queued(ctx, c, added.QueuedSubmission.ID)
	return nil
}

// queued settles a message that the queue holds, which only a wake gets out of
// it.
func (r *Receipt) queued(ctx context.Context, c session.Connection, id string) {
	r.NativeID = id
	r.set(Accepted, "the thread queue holds "+id)
	if c.Capabilities.Supports("wake", "start") {
		r.Wake = wakeCodex(ctx, c.ID)
	}
}

// wakeCodex asks Desktop to resume the thread.
func wakeCodex(ctx context.Context, thread string) Wake {
	output, err := exec.CommandContext(ctx, "/usr/bin/open", "-g", "-a", codex.Desktop, "codex://threads/wake/"+thread).CombinedOutput()
	if err != nil {
		return Wake{WakeFailed, err.Error() + ": " + strings.TrimSpace(string(output))}
	}
	return Wake{WakeRequested, "Desktop was asked to resume the thread; it does not confirm"}
}

// recheckCodex finds the submission in the queue, or in the turn that took it.
func recheckCodex(ctx context.Context, c session.Connection, r *Receipt) error {
	client, err := codex.Start(ctx, c.Route.Executable, c.Route.Env)
	if err != nil {
		return err
	}
	defer client.Close()
	queued, found, err := find(client, "thread/queue/list", map[string]any{"threadId": c.ID},
		func(q queuedCodex) bool { return q.MessageID == r.MessageID })
	if err != nil {
		return err
	}
	if found {
		r.queued(ctx, c, queued.ID)
		return nil
	}
	_, found, err = find(client, "thread/turns/list", map[string]any{"threadId": c.ID, "itemsView": "full"},
		func(t codexTurn) bool { return t.took(r.MessageID) })
	if found {
		r.set(Accepted, "a turn recorded "+r.MessageID)
	}
	return err
}

// queuedCodex is a submission in the queue of a thread.
type queuedCodex struct {
	ID        string `json:"id"`
	MessageID string `json:"clientUserMessageId"`
}

type codexTurn struct {
	Items []struct {
		Type      string `json:"type"`
		MessageID string `json:"clientId"`
	} `json:"items"`
}

func (t codexTurn) took(message string) bool {
	for _, item := range t.Items {
		if item.Type == "userMessage" && item.MessageID == message {
			return true
		}
	}
	return false
}

// find returns the first match in all pages of a list.
func find[T any](client *codex.Client, method string, params map[string]any, match func(T) bool) (item T, found bool, err error) {
	for {
		var page struct {
			Data       []T    `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := client.Call(method, params, &page); err != nil {
			return item, false, err
		}
		if i := slices.IndexFunc(page.Data, match); i >= 0 {
			return page.Data[i], true, nil
		}
		if page.NextCursor == "" {
			return item, false, nil
		}
		params["cursor"] = page.NextCursor
	}
}
