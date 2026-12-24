package message

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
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
	conn, hangUp, err := dial(ctx, c.Route.Address)
	if err != nil {
		return err
	}
	defer hangUp()
	if _, err := writeLine(conn, map[string]string{"type": "auth", "token": c.Route.Secret}); err != nil {
		return err
	}
	seen := transcripts{}
	seen.skip(c)
	r.Submitted, err = writeLine(conn, map[string]any{"type": "user", "uuid": r.MessageID, "session_id": c.ID, "from": r.MessageID,
		"priority": claudePriority[r.Timing], "message": map[string]string{"role": "user", "content": r.text}})
	if err != nil && r.Submitted {
		r.set(Unconfirmed, err.Error())
		return nil
	}
	if err != nil {
		return err
	}
	r.set(Unconfirmed, "written to the inbox; the transcript does not record its delivery yet")
	poll(ctx, 3*time.Second, func() bool { seen.search(c, r); return r.Outcome == Accepted })
	return nil
}

// recheckClaude finds the delivery in the transcript.
func recheckClaude(_ context.Context, c session.Connection, r *Receipt) error {
	return transcripts{}.search(c, r)
}

// transcripts is how far the files that record a session were searched.
type transcripts map[string]int64

// skip passes over what the files hold already.
func (t transcripts) skip(c session.Connection) {
	paths, _ := filepath.Glob(c.Route.Records)
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil {
			t[path] = info.Size()
		}
	}
}

// search settles the receipt if a record added since the last search shows the
// delivery. A transcript can be large, so none is read twice.
func (t transcripts) search(c session.Connection, r *Receipt) error {
	found, err := t.find(c, func(line []byte) bool { return delivers(line, r.MessageID) })
	if found {
		r.set(Accepted, "the transcript records the delivery of "+r.MessageID)
	}
	return err
}

// find reports whether a record added since the last search matches.
func (t transcripts) find(c session.Connection, match func([]byte) bool) (bool, error) {
	paths, err := filepath.Glob(c.Route.Records)
	if err != nil {
		return false, err
	}
	for _, path := range paths {
		if found, err := t.findIn(path, match); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

func (t transcripts) findIn(path string, match func([]byte) bool) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	if _, err := file.Seek(t[path], io.SeekStart); err != nil {
		return false, err
	}
	for lines := bufio.NewReader(file); ; {
		line, err := lines.ReadBytes('\n')
		if match(line) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil // the next search reads an unfinished line again
		}
		if err != nil {
			return false, err
		}
		t[path] += int64(len(line))
	}
}

// delivers reports whether a record names the message as its sender. The
// earlier record of the enqueue has only the text, which another message can
// share, so it is no evidence for this one.
func delivers(line []byte, id string) bool {
	type origin struct{ From string }
	var record struct {
		Origin     origin
		Attachment struct{ Origin origin }
	}
	return bytes.Contains(line, []byte(id)) && json.Unmarshal(line, &record) == nil &&
		(record.Origin.From == id || record.Attachment.Origin.From == id)
}
