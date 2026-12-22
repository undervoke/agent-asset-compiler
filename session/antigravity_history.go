package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/internal/wire"
)

// Types of the steps that a conversation consists of.
const (
	agyInput      = 14
	agyAnswer     = 15
	agyError      = 17
	agyCheckpoint = 23
	agyMessage    = 101 // from another program
	agyResult     = 132
)

// Statuses of a step.
const (
	agyDone   = 3
	agyFailed = 7
)

// listAntigravity goes by the index of conversations. agy adds one that APK
// made only when it resumes it, so the files outside the index count too.
func listAntigravity(ctx context.Context, dir string, limit int) ([]Saved, error) {
	root := filepath.Join(dir, "antigravity-cli")
	rows, err := agyIndex(ctx, dir, "")
	if err != nil {
		return nil, err
	}
	var list []Saved
	indexed := map[string]bool{}
	for _, r := range rows {
		id := r.text("conversation_id")
		indexed[id] = true
		if r.text("parent_conversation_id") != "" {
			continue // a subagent
		}
		saved := Saved{Identity: Identity{ID: id}, Path: filepath.Join(root, "conversations", id+".db"), Title: cmp.Or(r.text("title"), r.text("preview"))}
		saved.UpdatedAt, _ = r["last_modified_time"].(time.Time)
		var folders []string
		if json.Unmarshal([]byte(r.text("workspace_uris")), &folders) == nil && len(folders) > 0 {
			saved.CWD = filePath(folders[0])
		}
		list = append(list, saved)
	}
	files := slices.DeleteFunc(find(root, "conversations/*.db"), func(path string) bool {
		return indexed[strings.TrimSuffix(filepath.Base(path), ".db")]
	})
	others, err := newest(ctx, files, limit, func(path string) (Saved, bool) {
		t, err := readAntigravity(ctx, dir, "", path)
		if err != nil || len(t.records) == 0 {
			return Saved{}, false
		}
		return t.Saved, true
	})
	return latest(append(list, others...), limit), err
}

// agyIndex reads the index of conversations, which a new store lacks.
func agyIndex(ctx context.Context, dir, clause string, arguments ...any) ([]row, error) {
	db, err := openDatabase(filepath.Join(dir, "antigravity-cli", "conversation_summaries.db"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return query(ctx, db, "SELECT * FROM conversation_summaries"+clause, arguments...)
}

func filePath(uri string) string {
	if u, err := url.Parse(uri); err == nil && u.Scheme == "file" {
		return filepath.FromSlash(u.Path)
	}
	return ""
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func readAntigravity(ctx context.Context, dir, id, path string) (*transcript, error) {
	path, err := located(dir, path, "antigravity-cli/conversations/"+id+".db")
	if err != nil {
		return nil, err
	}
	db, err := openDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	t := &transcript{Saved: Saved{Identity: Identity{ID: strings.TrimSuffix(filepath.Base(path), ".db")}, Path: path, UpdatedAt: changed(path)}}
	about, err := query(ctx, db, "SELECT data FROM trajectory_metadata_blob WHERE id = 'main'")
	if err != nil {
		return nil, err
	}
	if len(about) > 0 {
		meta, _ := wire.Parse(about[0].blob("data"))
		t.CWD = filePath(cmp.Or(meta.String(7), meta.Sub(1).String(1)))
	}
	steps, err := query(ctx, db, "SELECT idx, step_type, status, metadata, step_payload FROM steps ORDER BY idx")
	if err != nil {
		return nil, err
	}
	for _, step := range steps {
		t.antigravity(step)
	}
	t.Title = cmp.Or(agyTitle(ctx, dir, t.ID), t.firstPrompt())
	return t, nil
}

// agyTitle returns the title that the index of conversations has for one.
func agyTitle(ctx context.Context, dir, id string) string {
	rows, _ := agyIndex(ctx, dir, " WHERE conversation_id = ?", id)
	if len(rows) == 0 {
		return ""
	}
	return cmp.Or(rows[0].text("title"), rows[0].text("preview"))
}

// antigravity adds one step.
func (t *transcript) antigravity(step row) {
	meta, _ := wire.Parse(step.blob("metadata"))
	body, err := wire.Parse(step.blob("step_payload"))
	kind := int(step.integer("step_type"))
	if err != nil {
		t.unread("step %d could not be read", step.integer("idx"))
	}
	raw := encode(step)
	record := Record{ID: cmp.Or(meta.String(35), t.place(raw)), Kind: MessageRecord, Raw: raw}
	if at := meta.Sub(1); at.Has(1) {
		record.Time = time.Unix(int64(at.Uint(1)), int64(at.Uint(2))).UTC()
	}
	// All steps that one prompt led to belong to one execution, also a prompt
	// that joined it. One without an execution waits for the next.
	execution := meta.String(12)
	if (kind == agyInput || kind == agyMessage) && execution != "" && (t.open() == "" || execution != t.last()) {
		t.begin(execution)
	}
	record.Turn = t.open()
	if execution != "" && execution == t.last() {
		record.Turn = execution
	}
	switch kind {
	case agyInput:
		input := body.Sub(19)
		record.Role = UserRole
		record.Synthetic = meta.Uint(3) != 4
		record.Parts = []Part{{Kind: TextPart, Text: cmp.Or(input.String(2), input.Sub(3).String(1))}}
		if agyCommand(input) == "compact" {
			t.compacting = record.Turn
		}
	case agyMessage:
		record.Role, record.Synthetic = UserRole, true
		record.Parts = []Part{{Kind: TextPart, Text: body.Sub(114).String(1)}}
	case agyAnswer:
		record.Role, record.Parts = AssistantRole, agyParts(body.Sub(20))
		if step.integer("status") == agyDone && !slices.ContainsFunc(record.Parts, func(p Part) bool { return p.Kind == ToolCallPart }) {
			t.settle(Completed)
		} else {
			t.settle(InProgress)
		}
	case agyCheckpoint:
		record.Kind = CompactionRecord
		t.summarize(record, agySummary(body.Sub(30)))
		if t.compacting != "" && t.compacting == t.open() {
			t.settle(Completed) // no answer follows
		}
	case agyError:
		record.Kind = OtherRecord
		t.settle(Failed) // a later answer of the same turn revises it
	default:
		t.agyResult(kind, meta.Sub(4), body, step.integer("status"), &record)
	}
	t.add(record)
}

// agyResult reads a step that ran a tool. Any other is bookkeeping.
func (t *transcript) agyResult(kind int, call, body wire.Message, status int64, record *Record) {
	if len(call) == 0 {
		record.Kind = OtherRecord
		return
	}
	part := Part{Kind: ToolResultPart, CallID: call.String(1), Name: call.String(2), Text: body.Sub(140, 2).String(1)}
	if kind != agyResult {
		t.limit("results of %s are stored in a form that is not interpreted", part.Name)
	}
	if failure := body.Sub(31); len(failure) > 0 {
		part.Text, part.Failed = cmp.Or(failure.String(3), failure.String(2)), true
	} else if status != agyDone {
		record.Kind = OtherRecord // the tool has not finished
	}
	record.Role, record.Parts = ToolRole, []Part{part}
	t.settle(InProgress)
}

// agyCommand returns the name of the command that an input runs, or "".
func agyCommand(input wire.Message) (name string) {
	for _, raw := range input.All(3) {
		item, _ := wire.Parse(raw)
		name = cmp.Or(name, item.Sub(2, 27, 1).String(1))
	}
	return name
}

func agyParts(answer wire.Message) (parts []Part) {
	if text := answer.String(3); text != "" {
		parts = append(parts, Part{Kind: ReasoningPart, Text: text})
	}
	if text := cmp.Or(answer.String(8), answer.String(1)); text != "" {
		parts = append(parts, Part{Kind: TextPart, Text: text})
	}
	for _, raw := range answer.All(7) {
		call, _ := wire.Parse(raw)
		parts = append(parts, Part{Kind: ToolCallPart, CallID: call.String(1), Name: call.String(2), Input: json.RawMessage(call.Bytes(3))})
	}
	return parts
}

// agySummary returns what the model gets of a checkpoint: the latest inputs and
// the summary, or nothing without the latter.
func agySummary(checkpoint wire.Message) string {
	summary, inputs := checkpoint.String(5), checkpoint.All(30)
	if strings.TrimSpace(summary) == "" || len(inputs) == 0 {
		return summary
	}
	list := "Recent user requests:\n"
	for _, raw := range inputs {
		input, _ := wire.Parse(raw)
		list += "- " + input.String(1) + "\n"
	}
	return list + "\n" + summary
}

// agySchema is what agy 1.6.1 creates.
const agySchema = `
CREATE TABLE trajectory_meta (trajectory_id text,cascade_id text,trajectory_type integer,source integer,PRIMARY KEY (trajectory_id));
CREATE TABLE steps (idx integer,step_type integer NOT NULL DEFAULT 0,status integer NOT NULL DEFAULT 0,has_subtrajectory numeric NOT NULL DEFAULT false,metadata blob,error_details blob,permissions blob,task_details blob,render_info blob,step_payload blob,step_format integer NOT NULL DEFAULT 0,PRIMARY KEY (idx));
CREATE INDEX idx_steps_status ON steps(status);
CREATE INDEX idx_steps_step_type ON steps(step_type);
CREATE TABLE gen_metadata (idx integer,data blob,size integer NOT NULL DEFAULT 0,PRIMARY KEY (idx));
CREATE TABLE executor_metadata (idx integer,data blob,PRIMARY KEY (idx));
CREATE TABLE parent_references (idx integer,data blob,PRIMARY KEY (idx));
CREATE TABLE trajectory_metadata_blob (id text DEFAULT "main",data blob,PRIMARY KEY (id));
CREATE TABLE battle_mode_infos (idx integer,data blob,PRIMARY KEY (idx));
PRAGMA user_version = 1;`

type agyStep struct {
	kind, status            int
	metadata, body, failure []byte
}

// agyWriter collects the steps of a conversation.
type agyWriter struct {
	id, trajectory string
	execution      string // that of the last input
	calls          map[string][]byte
	steps          []agyStep
}

func (w *agyWriter) add(kind, source int, at time.Time, call, body, failure []byte) {
	stamp := append(wire.Uint(1, uint64(at.Unix())), wire.Uint(2, uint64(at.Nanosecond()))...)
	metadata := append(wire.Bytes(1, stamp), wire.Uint(3, uint64(source))...)
	if call != nil {
		metadata = append(metadata, wire.Bytes(4, call)...)
	}
	if w.execution != "" {
		metadata = append(metadata, wire.String(12, w.execution)...)
	}
	metadata = append(metadata, wire.Bytes(20, wire.String(1, w.trajectory), wire.Uint(2, uint64(len(w.steps))), wire.String(4, w.id))...)
	metadata = append(metadata, wire.String(35, strings.ReplaceAll(host.UUID(), "-", ""))...)
	status := agyDone
	if failure != nil {
		status, body = agyFailed, append(wire.Bytes(31, failure), body...)
	}
	payload := append(wire.Uint(1, uint64(kind)), wire.Uint(4, uint64(status))...)
	w.steps = append(w.steps, agyStep{kind, status, metadata, append(append(payload, wire.Bytes(5, metadata)...), body...), failure})
}

func (w *agyWriter) record(r Record) {
	text := r.text()
	switch r.Role {
	case UserRole:
		source := 4 // the user
		if w.execution = host.UUID(); r.aside {
			source, w.execution = 5, ""
		}
		w.add(agyInput, source, r.Time, nil, wire.Bytes(19, wire.String(2, text), wire.Bytes(3, wire.String(1, text))), nil)
	case AssistantRole:
		var body []byte
		if text != "" {
			body = append(wire.String(1, text), wire.String(8, text)...)
		}
		for _, p := range r.Parts {
			if p.Kind == ToolCallPart {
				w.calls[p.CallID] = append(append(wire.String(1, p.CallID), wire.String(2, p.Name)...), wire.Bytes(3, p.Input)...)
				body = append(body, wire.Bytes(7, w.calls[p.CallID])...)
			}
		}
		w.add(agyAnswer, 2, r.Time, nil, wire.Bytes(20, body, wire.Uint(12, 2)), nil)
	case ToolRole:
		for _, p := range r.Parts {
			var failure []byte
			if p.Failed {
				failure = append(wire.String(2, p.Text), wire.String(3, p.Text)...)
			}
			w.add(agyResult, 2, r.Time, w.calls[p.CallID], wire.Bytes(140, wire.Bytes(2, wire.String(1, p.Text))), failure)
		}
	}
}

func writeAntigravity(ctx context.Context, dir string, d *draft) (Saved, error) {
	w := agyWriter{id: host.UUID(), trajectory: host.UUID(), calls: map[string][]byte{}}
	saved := Saved{Identity: Identity{ID: w.id}, Path: filepath.Join(dir, "antigravity-cli", "conversations", w.id+".db")}
	for _, r := range d.records {
		w.record(r)
	}
	now, folder := time.Now(), fileURI(d.cwd)
	about := append(wire.Bytes(1, wire.String(1, folder)), wire.Bytes(2, wire.Uint(1, uint64(now.Unix())), wire.Uint(2, uint64(now.Nanosecond())))...)
	about = append(append(about, wire.String(3, host.UUID())...), wire.String(7, folder)...)
	return saved, create(saved.Path, func(path string) error { return w.save(ctx, path, about) })
}

func (w *agyWriter) save(ctx context.Context, path string, about []byte) error {
	db, err := sql.Open("sqlite", databaseURL(path))
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, agySchema); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO trajectory_meta VALUES (?, ?, 4, 17)", w.trajectory, w.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO trajectory_metadata_blob VALUES ('main', ?)", about); err != nil {
		return err
	}
	for i, s := range w.steps {
		if _, err := tx.ExecContext(ctx, "INSERT INTO steps (idx, step_type, status, metadata, step_payload, error_details) VALUES (?, ?, ?, ?, ?, ?)", i, s.kind, s.status, s.metadata, s.body, s.failure); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return db.Close()
}
