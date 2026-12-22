package session

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

type codexLine struct {
	Timestamp time.Time
	Ordinal   *int
	Type      string
	Payload   json.RawMessage
}

type codexItem struct {
	Type      string
	ID        string
	Role      string
	Content   []codexContent
	Name      string
	CallID    string `json:"call_id"`
	Arguments string
	Input     string
	Output    json.RawMessage
	Action    json.RawMessage
	Summary   []codexContent
	Metadata  struct {
		Turn  string   `json:"turn_id"`
		Kinds []string `json:"content_item_kinds"`
	} `json:"internal_chat_message_metadata_passthrough"`
}

type codexContent struct{ Type, Text string }

func listCodex(ctx context.Context, dir string, limit int) ([]Saved, error) {
	rows, err := codexThreads(ctx, dir, " ORDER BY updated_at DESC")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var list []Saved
	for _, r := range rows {
		if len(list) == limit {
			break
		}
		// Subagents are threads too, and have an object as their source.
		if strings.HasPrefix(r.text("source"), "{") {
			continue
		}
		list = append(list, codexSaved(r))
	}
	return list, err
}

func codexSaved(r row) Saved {
	at := millis(r.integer("updated_at_ms"))
	if at.IsZero() {
		at = millis(r.integer("updated_at") * 1000)
	}
	return Saved{Identity: Identity{ID: r.text("id")}, Path: r.text("rollout_path"), CWD: r.text("cwd"), UpdatedAt: at,
		Title: cmp.Or(r.text("name"), r.text("title"), r.text("preview"), r.text("first_user_message"))}
}

// codexThreads reads the index of threads, whose file is named after the
// version of its schema.
func codexThreads(ctx context.Context, dir, clause string, arguments ...any) ([]row, error) {
	latest, version := "", -1
	for _, path := range find(dir, "state_*.sqlite") {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "state_"), ".sqlite")
		if n, err := strconv.Atoi(name); err == nil && n > version {
			latest, version = path, n
		}
	}
	if latest == "" {
		return nil, os.ErrNotExist
	}
	db, err := openDatabase(latest)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return query(ctx, db, "SELECT * FROM threads"+clause, arguments...)
}

func readCodex(ctx context.Context, dir, id, path string) (*transcript, error) {
	path, err := codexRollout(dir, id, path)
	if err != nil {
		return nil, err
	}
	t := &transcript{Saved: Saved{Path: path, UpdatedAt: changed(path)}}
	lines, err := t.codexLines(dir, path, -1, map[string]bool{})
	if err != nil {
		return nil, err
	}
	for _, line := range lines {
		t.codex(line.codexLine, line.raw)
	}
	if t.ID == "" {
		return nil, errors.New(path + " is not a Codex rollout")
	}
	if rows, err := codexThreads(ctx, dir, " WHERE id = ?", t.ID); err == nil && len(rows) == 1 {
		t.Title = codexSaved(rows[0]).Title
	}
	t.Title = cmp.Or(t.Title, t.firstPrompt())
	return t, nil
}

func codexRollout(dir, id, path string) (string, error) {
	name := "rollout-*-" + id + ".jsonl"
	return located(dir, path, "sessions/*/*/*/"+name, "sessions/*/*/*/"+name+".zst", "archived_sessions/"+name, "archived_sessions/"+name+".zst")
}

type codexStored struct {
	codexLine
	raw json.RawMessage
}

// codexLines reads a rollout up to an ordinal, or all of it for -1. A fork
// stores only its own records and where the ones before them are.
func (t *transcript) codexLines(dir, path string, end int, seen map[string]bool) ([]codexStored, error) {
	seen[path] = true
	read := readLines
	if strings.HasSuffix(path, ".zst") {
		read = readCompressed
	}
	raws, bad, torn, err := read(path)
	if err != nil {
		return nil, err
	}
	var lines []codexStored
	for i, raw := range raws {
		var line codexLine
		if json.Unmarshal(raw, &line) != nil {
			bad++
			continue
		}
		if line.Ordinal == nil {
			line.Ordinal = &i
		}
		if end >= 0 && *line.Ordinal >= end {
			break
		}
		if line.Type == "session_meta" && len(lines) == 0 {
			lines = t.codexBase(dir, line.Payload, seen)
		}
		lines = append(lines, codexStored{line, raw})
	}
	t.damaged(path, bad, torn)
	return lines, nil
}

// codexBase reads the header of a rollout and returns what comes before its own
// records.
func (t *transcript) codexBase(dir string, header json.RawMessage, seen map[string]bool) []codexStored {
	var meta struct {
		ID, CWD string
		Base    *struct {
			Thread string `json:"thread_id"`
			End    int    `json:"end_ordinal_exclusive"`
		} `json:"history_base"`
	}
	json.Unmarshal(header, &meta)
	if t.ID == "" {
		t.ID, t.CWD = meta.ID, meta.CWD
	}
	if meta.Base == nil {
		return nil
	}
	path, err := codexRollout(dir, meta.Base.Thread, "")
	if err == nil && !seen[path] {
		var lines []codexStored
		if lines, err = t.codexLines(dir, path, meta.Base.End, seen); err == nil {
			return lines
		}
	}
	t.unread("thread %s, which this one was forked from, cannot be read, so nothing before the fork is known", meta.Base.Thread)
	return nil
}

func readCompressed(path string) (lines []json.RawMessage, bad int, torn bool, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, false, err
	}
	defer file.Close()
	decoder, err := zstd.NewReader(file)
	if err != nil {
		return nil, 0, false, err
	}
	defer decoder.Close()
	content, err := io.ReadAll(decoder)
	lines, bad, torn = splitLines(content)
	return lines, bad, torn, err
}

// codex adds one record of a rollout.
func (t *transcript) codex(line codexLine, raw json.RawMessage) {
	record := Record{Kind: OtherRecord, Turn: t.open(), Time: line.Timestamp, Raw: raw}
	switch line.Type {
	case "event_msg":
		t.codexEvent(line.Payload, &record)
	case "response_item":
		var item codexItem
		if json.Unmarshal(line.Payload, &item) != nil {
			t.unread("an item of %s could not be read", line.Timestamp.Format(time.RFC3339))
		}
		item.into(&record)
	case "compacted":
		record.Kind, record.ID = CompactionRecord, "compacted"
		t.add(record)
		t.codexCompacted(line.Payload, t.records[len(t.records)-1])
		return
	}
	t.add(record)
}

func (t *transcript) codexEvent(payload json.RawMessage, record *Record) {
	var event struct {
		Type  string
		Turn  string `json:"turn_id"`
		Error json.RawMessage
		Turns int `json:"num_turns"`
	}
	json.Unmarshal(payload, &event)
	switch event.Type {
	case "task_started", "turn_started":
		t.begin(cmp.Or(event.Turn, "turn"))
		record.Turn = t.last()
	case "task_complete", "turn_complete":
		t.settle(Completed)
		if len(event.Error) > 0 && string(event.Error) != "null" {
			t.settle(Failed)
		}
	case "turn_aborted":
		t.settle(Interrupted)
	case "thread_rolled_back":
		t.rollBack(event.Turns)
		record.Turn = ""
	}
}

// codexCompacted reads the context that a compaction left, which Codex stores
// whole.
func (t *transcript) codexCompacted(payload json.RawMessage, boundary Record) {
	var stored struct {
		Message     string
		Replacement []json.RawMessage `json:"replacement_history"`
	}
	json.Unmarshal(payload, &stored)
	if stored.Replacement == nil {
		t.summarize(boundary, stored.Message)
		t.limit("compaction %s does not store which messages it kept", boundary.ID)
		return
	}
	one := t.summarize(boundary, "")
	one.replaced = []Record{}
	for _, raw := range stored.Replacement {
		var item codexItem
		json.Unmarshal(raw, &item)
		r := Record{Kind: OtherRecord, Time: boundary.Time, index: -1}
		item.into(&r)
		if t.turn(item.Metadata.Turn) {
			r.Turn = item.Metadata.Turn
		}
		switch {
		case slices.Contains(item.Metadata.Kinds, "compaction.summary"), stored.Message != "" && r.text() == stored.Message:
			one.Summary, one.State = r.text(), ReadableSummary
			r.ID, r.Kind, r.Synthetic, r.Turn = boundary.ID, SummaryRecord, true, ""
		case r.Kind == MessageRecord && r.Role != SystemRole:
			one.Retained = append(one.Retained, r.ID)
		}
		one.replaced = append(one.replaced, r)
	}
}

func (t *transcript) turn(id string) bool {
	return slices.ContainsFunc(t.turns, func(one Turn) bool { return one.ID == id })
}

// rollBack removes the last turns that began with an input of the user.
func (t *transcript) rollBack(turns int) {
	from := len(t.records)
	for ; turns > 0; turns-- {
		at := -1
		for i := from - 1; i >= 0; i-- {
			if r := t.records[i]; r.Kind == MessageRecord && r.Role == UserRole {
				at = i
				break
			}
		}
		if at < 0 {
			break
		}
		turn := t.records[at].Turn
		for from = at; turn != "" && from > 0 && t.records[from-1].Turn == turn; {
			from--
		}
	}
	for _, r := range t.records[from:] {
		t.turns = slices.DeleteFunc(t.turns, func(one Turn) bool { return one.ID == r.Turn })
	}
	t.records = t.records[:from]
	t.compactions = slices.DeleteFunc(t.compactions, func(one compaction) bool { return one.at > from })
}

// into fills a record from an item of the conversation.
func (item codexItem) into(r *Record) {
	r.ID, r.Kind = item.ID, MessageRecord
	switch item.Type {
	case "message":
		r.Role = Role(item.Role)
		for _, c := range item.Content {
			if strings.HasSuffix(c.Type, "text") {
				r.Parts = append(r.Parts, Part{Kind: TextPart, Text: c.Text})
			} else {
				r.Parts = append(r.Parts, Part{Kind: AttachmentPart, Name: strings.TrimPrefix(c.Type, "input_")})
			}
		}
		if item.Role == "developer" {
			r.Role = SystemRole
		}
		if item.Role == "user" {
			r.Role, r.Synthetic = codexUser(item.Metadata.Kinds, r.text())
		}
	case "reasoning":
		r.Role = AssistantRole
		part := Part{Kind: ReasoningPart}
		for _, c := range append(item.Summary, item.Content...) {
			part.Text += c.Text
		}
		r.Parts = []Part{part}
	case "function_call", "custom_tool_call", "local_shell_call":
		r.Role = AssistantRole
		input := json.RawMessage(item.Arguments)
		if item.Type == "local_shell_call" {
			input, item.Name = item.Action, "local_shell"
		}
		if !json.Valid(input) {
			input, _ = json.Marshal(cmp.Or(item.Arguments, item.Input))
		}
		r.Parts = []Part{{Kind: ToolCallPart, CallID: cmp.Or(item.CallID, item.ID), Name: item.Name, Input: input}}
	case "function_call_output", "custom_tool_call_output":
		r.Role = ToolRole
		output := item.Output
		var structured struct{ Content json.RawMessage }
		if json.Unmarshal(output, &structured) == nil && structured.Content != nil {
			output = structured.Content
		}
		r.Parts = resultParts(item.CallID, item.Name, bytes.ReplaceAll(output, []byte(`"type":"input_text"`), []byte(`"type":"text"`)), false)
	default:
		r.Kind = OtherRecord
	}
}

// codexUser tells what the user sent from what Codex adds in their name.
func codexUser(kinds []string, text string) (role Role, synthetic bool) {
	for _, kind := range kinds {
		if strings.HasPrefix(kind, "user.") {
			return UserRole, false
		}
	}
	for _, kind := range kinds {
		if strings.HasSuffix(kind, "environment_context") || strings.HasSuffix(kind, "turn_aborted") || strings.HasSuffix(kind, "instructions") {
			return SystemRole, false
		}
	}
	for _, prefix := range []string{"<environment_context>", "<turn_aborted>", "<user_instructions>", "# AGENTS.md instructions"} {
		if strings.HasPrefix(text, prefix) {
			return SystemRole, false
		}
	}
	return UserRole, len(kinds) > 0
}
