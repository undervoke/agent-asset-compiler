package message

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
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
	seen := transcripts{}
	seen.skip(c)
	r.Submitted = true
	if err := encoder.Encode(map[string]any{"type": "user", "uuid": r.MessageID, "session_id": c.ID, "from": r.MessageID,
		"priority": claudePriority[r.Timing], "message": map[string]string{"role": "user", "content": r.text}}); err != nil {
		r.set(Unconfirmed, err.Error())
		return nil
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
	paths, err := filepath.Glob(c.Route.Records)
	if err != nil {
		return err
	}
	for _, path := range paths {
		found, err := t.searchFile(path, r.MessageID)
		if err != nil {
			return err
		}
		if found {
			r.set(Accepted, "the transcript records the delivery of "+r.MessageID)
			return nil
		}
	}
	return nil
}

func (t transcripts) searchFile(path, id string) (bool, error) {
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
		if delivers(line, id) {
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
