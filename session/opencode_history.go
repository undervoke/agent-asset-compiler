package session

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

const opencodeSessions = "SELECT id, title, directory, time_updated, revert FROM session_v2"

func listOpenCode(ctx context.Context, dir string, limit int) ([]Saved, error) {
	path := filepath.Join(dir, "opencode.db")
	db, err := openDatabase(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer db.Close()
	// Subagents are sessions with a parent.
	rows, err := query(ctx, db, opencodeSessions+" WHERE parent_id IS NULL ORDER BY time_updated DESC LIMIT ?", limit)
	var list []Saved
	for _, r := range rows {
		saved := opencodeSaved(r, path)
		if saved.Title == "" {
			saved.Title = opencodeFirstPrompt(ctx, dir, saved.ID)
		}
		list = append(list, saved)
	}
	return list, err
}

// opencodeFirstPrompt stands in for the title of a session, which OpenCode
// gives only once the user prompts, not for injected messages.
func opencodeFirstPrompt(ctx context.Context, dir, id string) string {
	t, err := readOpenCode(ctx, dir, id, "")
	if err != nil {
		return ""
	}
	return t.Title
}

func opencodeSaved(r row, path string) Saved {
	return Saved{Identity: Identity{ID: r.text("id")}, Path: path, Title: r.text("title"), CWD: r.text("directory"), UpdatedAt: millis(r.integer("time_updated"))}
}

func readOpenCode(ctx context.Context, dir, id, path string) (*transcript, error) {
	if path != "" {
		return nil, errors.New("OpenCode keeps all sessions in one database; select one by its ID")
	}
	path = filepath.Join(dir, "opencode.db")
	session, messages, parts, err := opencodeRows(ctx, path, id)
	if err != nil {
		return nil, err
	}
	// A revert hides its message and the later ones until the next input, which
	// deletes them.
	var revert struct {
		Message string `json:"messageID"`
	}
	json.Unmarshal([]byte(session.text("revert")), &revert)
	t := &transcript{Saved: opencodeSaved(session, path)}
	for _, m := range messages {
		if m.text("id") == revert.Message {
			break
		}
		t.opencode(m, parts[m.text("id")])
	}
	t.Title = cmp.Or(t.Title, t.firstPrompt())
	return t, nil
}

// opencodeRows returns the rows of a session, its messages, and their parts by
// message.
func opencodeRows(ctx context.Context, path, id string) (session row, messages []row, parts map[string][]row, err error) {
	db, err := openDatabase(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, err
	}
	defer db.Close()
	// One transaction keeps the messages and their parts in step.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback()
	sessions, err := query(ctx, tx, opencodeSessions+" WHERE id = ?", id)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(sessions) == 0 {
		return nil, nil, nil, ErrNotFound
	}
	messages, err = query(ctx, tx, "SELECT id, type, seq, time_created, data FROM session_message WHERE session_id = ? ORDER BY seq", id)
	if err != nil {
		return nil, nil, nil, err
	}
	rows, err := query(ctx, tx, "SELECT message_id, ordinal, type, call_id, data FROM session_part WHERE session_id = ? ORDER BY message_id, ordinal", id)
	parts = map[string][]row{}
	for _, r := range rows {
		parts[r.text("message_id")] = append(parts[r.text("message_id")], r)
	}
	return sessions[0], messages, parts, err
}

type opencodePart struct {
	Type, Text, ID, Name string
	State                struct {
		Status  string
		Input   json.RawMessage
		Content json.RawMessage
		Error   struct{ Message string }
	}
}

type opencodeData struct {
	Text, Command, Output, Outcome, Status, Summary string
	Content                                         []json.RawMessage
	Files                                           []struct{ Mime, Name, Filename string }
	Metadata                                        struct {
		Keep string `json:"keepID"`
	}
}

var opencodeOutcomes = map[string]TurnState{"succeeded": Completed, "interrupted": Interrupted}

// opencode adds one message.
func (t *transcript) opencode(m row, stored []row) {
	raw := map[string]any{"message": m}
	if len(stored) > 0 {
		raw["parts"] = stored
	}
	record := Record{ID: m.text("id"), Kind: MessageRecord, Turn: t.open(), Time: millis(m.integer("time_created")), Raw: encode(raw)}
	var data opencodeData
	if json.Unmarshal([]byte(m.text("data")), &data) != nil {
		t.unread("message %s could not be read", record.ID)
	}
	record.Parts = data.parts()
	switch m.text("type") {
	case "user":
		record.Role = UserRole
		if record.Turn == "" {
			t.begin(record.ID)
		}
		record.Turn, t.loose = t.last(), 0
	case "synthetic", "skill", "shell":
		record.Role, record.Synthetic = UserRole, true
		if record.Parts == nil {
			t.limit("message %s of type %s could not be read", record.ID, m.text("type"))
		}
		t.offer(record)
		return
	case "system":
		record.Role = SystemRole
	case "assistant":
		record.Role = AssistantRole
		t.answer()
		record.Turn = t.last()
		for _, p := range stored {
			record.Parts = append(record.Parts, opencodeParts(json.RawMessage(p.text("data")))...)
		}
	case "idle":
		record.Kind = OtherRecord
		if record.Turn != "" { // it otherwise ends a compaction
			t.settle(cmp.Or(opencodeOutcomes[data.Outcome], Failed))
		}
	case "compaction":
		record.Kind = OtherRecord
		if data.Status == "completed" { // any other replaced nothing
			record.Kind = CompactionRecord
			t.keepFrom(t.summarize(record, data.Summary), data.Metadata.Keep)
		}
	default:
		record.Kind = OtherRecord
	}
	t.add(record)
}

// parts returns what a message holds in itself.
func (d opencodeData) parts() (parts []Part) {
	if d.Text != "" {
		parts = append(parts, Part{Kind: TextPart, Text: d.Text})
	}
	if d.Command != "" {
		parts = append(parts, ranCommand(d.Command, d.Output)...)
	}
	for _, f := range d.Files {
		parts = append(parts, Part{Kind: AttachmentPart, Name: cmp.Or(f.Name, f.Filename, f.Mime)})
	}
	for _, raw := range d.Content {
		parts = append(parts, opencodeParts(raw)...)
	}
	return parts
}

func opencodeParts(raw json.RawMessage) []Part {
	var p opencodePart
	json.Unmarshal(raw, &p)
	switch p.Type {
	case "text":
		return []Part{{Kind: TextPart, Text: p.Text}}
	case "reasoning":
		return []Part{{Kind: ReasoningPart, Text: p.Text}}
	case "tool":
		parts := []Part{{Kind: ToolCallPart, CallID: p.ID, Name: p.Name, Input: p.State.Input}}
		switch p.State.Status {
		case "completed":
			return append(parts, resultParts(p.ID, p.Name, p.State.Content, false)...)
		case "error":
			return append(parts, Part{Kind: ToolResultPart, CallID: p.ID, Name: p.Name, Text: p.State.Error.Message, Failed: true})
		}
		return parts
	}
	return []Part{{Kind: AttachmentPart, Name: p.Type}}
}
