package message

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// IdleCompacted tells what became of one CompactIdle request.
type IdleCompacted struct {
	Outcome CompactOutcome `json:"outcome"`
	// Reason is the evidence for the outcome.
	Reason string `json:"reason,omitempty"`
}

var idleCompactors = map[session.Surface]func(context.Context, session.Connection) (IdleCompacted, error){
	session.OpenCode:   compactOpenCode,
	session.Pi:         compactPi,
	session.ClaudeCode: compactClaude,
	session.Hermes:     compactHermes,
}

// CompactIdle asks a session that the user has open to compact its context,
// and waits until the harness settles that or ctx ends, which leaves the
// outcome unknown. Give ctx a deadline: a session that is closed meanwhile may
// never settle it. A session that is not idle refuses, so no turn is
// interrupted; in OpenCode, a turn that starts just after that check runs
// first, and the compaction follows even when the wait has ended. When to ask
// is up to the caller: the summary is a model call, which can cost. An error
// means that nothing was asked.
func CompactIdle(ctx context.Context, c session.Connection) (IdleCompacted, error) {
	row := c.Capabilities.Find("compact_idle", "request")
	compact := idleCompactors[c.Surface]
	if compact == nil || !c.Capabilities.Supports("compact_idle", "request") {
		return IdleCompacted{CompactUnsupported, cmp.Or(row.Note, "not supported")}, nil
	}
	if c.State != session.Connectable {
		return IdleCompacted{}, notConnectable(c)
	}
	if ctx.Err() != nil {
		return IdleCompacted{}, context.Cause(ctx)
	}
	return compact(ctx, c)
}

func compactOpenCode(ctx context.Context, c session.Connection) (IdleCompacted, error) {
	status, answer, err := openCode(ctx, c, http.MethodGet, "active", nil)
	if err != nil {
		return IdleCompacted{}, err
	}
	var active struct{ Data map[string]any }
	if status >= 300 || json.Unmarshal(answer, &active) != nil {
		return IdleCompacted{}, fmt.Errorf("the active sessions answered %d %s", status, answer)
	}
	if _, busy := active.Data[c.ID]; busy {
		return IdleCompacted{CompactRefused, "OpenCode lists the session as active"}, nil
	}
	status, answer, err = openCode(ctx, c, http.MethodPost, c.ID+"/compact", []byte(`{"delivery":"queue"}`))
	var admitted struct{ Data struct{ ID string } }
	switch {
	case err != nil:
		return IdleCompacted{CompactUnknown, err.Error()}, nil
	case status >= 500:
		return IdleCompacted{CompactUnknown, fmt.Sprintf("%d %s", status, answer)}, nil
	case status >= 300:
		return IdleCompacted{CompactFailed, fmt.Sprintf("%d %s", status, answer)}, nil
	case json.Unmarshal(answer, &admitted) != nil || admitted.Data.ID == "":
		return IdleCompacted{CompactUnknown, fmt.Sprintf("the compaction was admitted without an ID: %s", answer)}, nil
	}
	return awaitOpenCode(ctx, c, admitted.Data.ID), nil
}

// awaitOpenCode follows the compaction from the inbox to the message that
// records it.
func awaitOpenCode(ctx context.Context, c session.Connection, id string) IdleCompacted {
	got := IdleCompacted{CompactUnknown, waitEnded}
	left := false // the inbox, so that only a message can still hold it
	pollUntil(ctx, func() bool {
		status, answer, err := openCode(ctx, c, http.MethodGet, c.ID+"/message/"+id, nil)
		switch {
		case err != nil:
		case status < 300:
			found, settled := openCodeCompacted(answer)
			if settled {
				got = found
			}
			return settled
		case status != http.StatusNotFound:
			err = fmt.Errorf("the compaction message answered %d %s", status, answer)
		case left:
			err = errors.New("the compaction left the inbox without a message, as when another client removes it")
		default:
			var waits bool
			waits, err = waitsInOpenCode(ctx, c, id)
			left = !waits
		}
		if err != nil && ctx.Err() == nil {
			got.Reason = err.Error()
		}
		return err != nil
	})
	return got
}

// openCodeCompacted reads the message that records one compaction.
func openCodeCompacted(answer []byte) (got IdleCompacted, settled bool) {
	var message struct {
		Data struct {
			Status string
			Error  struct{ Type, Message string }
		}
	}
	if json.Unmarshal(answer, &message) != nil {
		return got, false
	}
	switch failure := message.Data.Error; {
	case message.Data.Status == "completed":
		return IdleCompacted{CompactCompleted, "OpenCode completed the compaction"}, true
	case message.Data.Status != "failed":
		return got, false
	case failure.Type == "compaction.unavailable":
		return IdleCompacted{CompactNothing, failure.Message}, true
	case failure.Type == "aborted", failure.Type == "compaction.interrupted":
		return IdleCompacted{CompactCancelled, failure.Message}, true
	default:
		return IdleCompacted{CompactFailed, failure.Message}, true
	}
}

// compactPi asks the receiver extension, which answers when Pi has settled the
// compaction. A receiver from before this request takes it for a query, not
// for a message to deliver.
func compactPi(ctx context.Context, c session.Connection) (IdleCompacted, error) {
	conn, hangUp, err := dial(ctx, c.Route.Address)
	if err != nil {
		return IdleCompacted{}, err
	}
	defer hangUp()
	if sent, err := writeLine(conn, map[string]any{"query": true, "compact": true}); err != nil && !sent {
		return IdleCompacted{}, err
	} else if err != nil {
		return IdleCompacted{CompactUnknown, err.Error()}, nil
	}
	// A summary takes longer than an answer to a message.
	conn.SetDeadline(time.Time{})
	if ctx.Err() != nil {
		conn.SetDeadline(time.Now()) // it can have ended before the line above
	}
	var answer struct {
		Compact CompactOutcome
		Error   string
	}
	if err := json.NewDecoder(conn).Decode(&answer); err != nil {
		if ctx.Err() != nil {
			return IdleCompacted{CompactUnknown, waitEnded}, nil
		}
		return IdleCompacted{CompactUnknown, "the receiver extension did not answer: " + err.Error()}, nil
	}
	switch answer.Compact {
	case "":
		return IdleCompacted{CompactUnsupported, "the installed receiver extension predates compaction; install the current message.PiReceiver"}, nil
	case CompactFailed:
		return IdleCompacted{piCompactFailure(answer.Error), answer.Error}, nil
	case CompactRefused:
		return IdleCompacted{CompactRefused, "Pi is not idle"}, nil
	}
	return IdleCompacted{answer.Compact, "Pi completed the compaction"}, nil
}

// claudeTakes is how long the plugin has to take a request, which it looks for
// twice a second.
const claudeTakes = 5 * time.Second

// compactClaude leaves a file for the plugin in message/claude and reads its
// answer from the transcript. A request that nobody takes is taken back.
func compactClaude(ctx context.Context, c session.Connection) (IdleCompacted, error) {
	id := host.UUID()
	seen := transcripts{}
	seen.skip(c)
	request, err := requestClaude(c, id)
	if err != nil {
		return IdleCompacted{}, err
	}
	poll(ctx, claudeTakes, func() bool {
		_, err := os.Stat(request)
		return errors.Is(err, fs.ErrNotExist)
	})
	// Only one side can remove the file, so a removal here means that no
	// session has the request or will get it.
	if err := os.Remove(request); err == nil && ctx.Err() != nil {
		return IdleCompacted{}, context.Cause(ctx)
	} else if err == nil {
		return IdleCompacted{CompactUnsupported, "no session with the plugin of message.ClaudeCompactor took the request"}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return IdleCompacted{CompactUnknown, err.Error()}, nil
	}
	got := IdleCompacted{CompactUnknown, waitEnded}
	pollUntil(ctx, func() bool {
		found, err := seen.find(c, func(line []byte) bool { return claudeCompacted(line, id, &got) })
		if err != nil {
			got.Reason = err.Error()
		}
		return found || err != nil
	})
	return got, nil
}

// requestClaude writes the file in one step, because the plugin can look at any
// moment.
func requestClaude(c session.Connection, id string) (path string, err error) {
	if err := os.MkdirAll(c.Route.Requests, 0o700); err != nil {
		return "", err
	}
	path = filepath.Join(c.Route.Requests, c.ID+"."+id+".json")
	content := fmt.Appendf(nil, `{"until":%d}`, time.Now().Add(claudeTakes).UnixMilli())
	if err := os.WriteFile(path+".new", content, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(path+".new", path)
}

// claudeCompacted reports whether a transcript record answers the request, and
// sets the outcome it tells.
func claudeCompacted(line []byte, id string, got *IdleCompacted) bool {
	var record struct {
		PluginRow struct {
			Data struct {
				ID string
				IdleCompacted
			}
		}
	}
	if !bytes.Contains(line, []byte(id)) || json.Unmarshal(line, &record) != nil || record.PluginRow.Data.ID != id {
		return false
	}
	*got = record.PluginRow.Data.IdleCompacted
	return true
}

//go:embed claude/.claude-plugin/plugin.json claude/hooks/hooks.json claude/hooks/register.ts
var claudePlugin embed.FS

// ClaudeCompactor returns the files of the plugin that CompactIdle needs in a
// Claude Code session, by their path in the plugin's directory. The caller
// installs them as Claude Code installs any plugin.
func ClaudeCompactor() map[string]string {
	files := map[string]string{}
	fs.WalkDir(claudePlugin, "claude", func(path string, entry fs.DirEntry, _ error) error {
		if !entry.IsDir() {
			content, _ := claudePlugin.ReadFile(path)
			files[strings.TrimPrefix(path, "claude/")] = string(content)
		}
		return nil
	})
	return files
}
