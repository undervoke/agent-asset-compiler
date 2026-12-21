package message

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/codex"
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
		QueuedSubmission struct{ ID string } `json:"queuedSubmission"`
	}
	r.Submitted = true
	err = client.Call("thread/queue/add", map[string]any{"threadId": c.ID, "clientUserMessageId": r.MessageID,
		"input": []any{map[string]any{"type": "text", "text": r.text, "text_elements": []any{}}}}, &added)
	switch {
	case errors.Is(err, codex.ErrRejected):
		r.set(Rejected, err.Error())
		return nil
	case err != nil:
		r.set(Unconfirmed, err.Error())
		return nil
	}
	r.NativeID = added.QueuedSubmission.ID
	if c.Capabilities.Supports("wake", "start") {
		r.Wake = wakeCodex(ctx, c.ID)
	}
	r.set(Accepted, "the thread queue holds "+r.NativeID)
	return nil
}

// wakeCodex asks Desktop to resume the thread.
func wakeCodex(ctx context.Context, thread string) Wake {
	output, err := exec.CommandContext(ctx, "/usr/bin/open", "-g", "-a", codex.Desktop, "codex://threads/wake/"+thread).CombinedOutput()
	if err != nil {
		return Wake{WakeFailed, string(output)}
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
	if queued, err := findQueued(client, c.ID, r); queued || err != nil {
		return err
	}
	var turns struct {
		Data []struct {
			Items []struct {
				Type, ID string
				ClientID string `json:"clientId"`
			}
		}
	}
	if err := client.Call("thread/turns/list", map[string]any{"threadId": c.ID, "itemsView": "full"}, &turns); err != nil {
		return err
	}
	for _, turn := range turns.Data {
		for _, item := range turn.Items {
			if item.Type == "userMessage" && item.ClientID == r.MessageID {
				r.set(Accepted, "a turn recorded "+r.MessageID)
				return nil
			}
		}
	}
	return nil
}

func findQueued(client *codex.Client, thread string, r *Receipt) (bool, error) {
	var queue struct {
		Data []struct {
			ID                  string
			ClientUserMessageID string `json:"clientUserMessageId"`
		}
	}
	if err := client.Call("thread/queue/list", map[string]any{"threadId": thread}, &queue); err != nil {
		return false, err
	}
	for _, item := range queue.Data {
		if item.ClientUserMessageID == r.MessageID {
			r.NativeID = item.ID
			r.set(Accepted, "the thread queue holds "+item.ID)
			return true, nil
		}
	}
	return false, nil
}
