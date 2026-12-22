package session

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

type piEntry struct {
	Type      string
	Version   int
	ID        string
	Parent    string `json:"parentId"`
	Timestamp time.Time
	CWD       string
	Name      string
	Message   struct {
		Role       string
		Content    json.RawMessage
		StopReason string `json:"stopReason"`
		CallID     string `json:"toolCallId"`
		Tool       string `json:"toolName"`
		Failed     bool   `json:"isError"`
		Command    string
		Output     string
		Excluded   bool `json:"excludeFromContext"`
	}
	Content     json.RawMessage
	Summary     string
	FirstKept   string `json:"firstKeptEntryId"`
	Target      string `json:"targetId"`
	Replacement json.RawMessage
}

// piFormat is the version of the session file, whose entries form a tree.
const piFormat = 3

func piFiles(dir string) []string { return append(find(dir, "*.jsonl"), find(dir, "*/*.jsonl")...) }

func listPi(ctx context.Context, dir string, limit int) ([]Saved, error) {
	return newest(ctx, piFiles(dir), limit, func(path string) (Saved, bool) {
		t, err := readPi(ctx, dir, "", path)
		if err != nil {
			return Saved{}, false
		}
		return t.Saved, true
	})
}

func readPi(_ context.Context, dir, id, path string) (*transcript, error) {
	path, err := located(dir, path, "*_"+id+".jsonl", "*/*_"+id+".jsonl")
	if err != nil {
		return nil, err
	}
	lines, bad, torn, err := readLines(path)
	if err != nil {
		return nil, err
	}
	var header piEntry
	if len(lines) == 0 || json.Unmarshal(lines[0], &header) != nil || header.Type != "session" {
		return nil, fmt.Errorf("%s is not a Pi session", path)
	}
	if header.Version != piFormat {
		return nil, fmt.Errorf("%s has version %d of the Pi session format; only version %d can be read", path, header.Version, piFormat)
	}
	t := &transcript{Saved: Saved{Identity: Identity{ID: header.ID}, Path: path, CWD: header.CWD, UpdatedAt: changed(path)},
		hidden: map[string]bool{}, edited: map[string][]Part{}}
	entries, places, title := make([]piEntry, len(lines)), map[string][]int{}, ""
	leaf := -1
	for i, line := range lines[1:] {
		e := &entries[i+1]
		if json.Unmarshal(line, e) != nil {
			bad++
			continue
		}
		if e.Type == "session_info" {
			title = e.Name
		}
		places[e.ID], leaf = append(places[e.ID], i+1), i+1
	}
	t.damaged(path, bad, torn)
	for _, i := range t.ancestry(leaf, places, func(i int) string { return entries[i].Parent }) {
		t.pi(entries[i], lines[i])
	}
	t.Title = cmp.Or(title, t.firstPrompt())
	return t, nil
}

// pi adds one entry of the active branch.
func (t *transcript) pi(e piEntry, raw json.RawMessage) {
	record := Record{ID: e.ID, Parent: e.Parent, Kind: OtherRecord, Turn: t.open(), Time: e.Timestamp, Raw: raw}
	switch e.Type {
	case "compaction":
		record.Kind = CompactionRecord
		one := t.summarize(record, e.Summary)
		one.kept = t.keepFrom(one, e.FirstKept) // the summary replaces what is before it
	case "context_edit":
		t.piEdit(e)
	case "custom_message":
		record.Kind, record.Role, record.Synthetic, record.Parts = MessageRecord, UserRole, true, claudeParts(e.Content)
		t.offer(record)
		return
	case "branch_summary":
		record.Kind, record.Role, record.Synthetic = MessageRecord, UserRole, true
		record.Parts = []Part{{Kind: TextPart, Text: "Summary of another branch of this conversation:\n" + e.Summary}}
	case "message":
		record.Kind = MessageRecord
		t.piMessage(e, &record)
	}
	t.add(record)
}

// piEdit replaces an earlier message for the model, or removes it.
func (t *transcript) piEdit(e piEntry) {
	content := e.Replacement
	if len(content) == 0 || string(content) == "null" {
		t.hidden[e.Target] = true
		return
	}
	delete(t.hidden, e.Target)
	var message struct{ Content json.RawMessage }
	if json.Unmarshal(content, &message) == nil && message.Content != nil {
		content = message.Content
	}
	t.edited[e.Target] = claudeParts(content)
	if i, found := t.after(e.Target); found && t.records[i-1].Role == ToolRole {
		was := t.records[i-1].Parts[0]
		t.edited[e.Target] = resultParts(was.CallID, was.Name, content, was.Failed)
	}
}

func (t *transcript) piMessage(e piEntry, record *Record) {
	m := e.Message
	record.Parts = claudeParts(m.Content)
	switch m.Role {
	case "user":
		record.Role = UserRole
		if record.Turn == "" || t.unmet() {
			t.begin(e.ID)
		}
		record.Turn, t.loose = t.last(), 0
	case "assistant":
		record.Role = AssistantRole
		t.answer()
		record.Turn = t.last()
		// Pi leaves out an answer that broke off.
		t.hidden[e.ID] = m.StopReason == "error" || m.StopReason == "aborted"
		t.settle(cmp.Or(piOutcomes[m.StopReason], Completed))
	case "toolResult":
		record.Role, record.Turn, record.Parts = ToolRole, t.last(), resultParts(m.CallID, m.Tool, m.Content, m.Failed)
	case "system":
		record.Role = SystemRole
	case "bashExecution":
		record.Role, record.Synthetic, record.Parts = UserRole, true, ranCommand(m.Command, m.Output)
		t.hidden[e.ID] = m.Excluded
	default:
		record.Kind = OtherRecord
		t.limit("messages of role %s are not interpreted", m.Role)
	}
}

var piOutcomes = map[string]TurnState{"error": Failed, "aborted": Interrupted, "toolUse": InProgress}

// unmet reports whether the last message called a tool that has no result yet.
// A new input then comes after the turn broke off: while it runs, Pi adds one
// only when all results are in.
func (t *transcript) unmet() bool {
	results := map[string]bool{}
	for _, r := range slices.Backward(t.records) {
		for _, p := range r.Parts {
			if p.Kind == ToolResultPart {
				results[p.CallID] = true
			}
		}
		if r.Role == AssistantRole {
			return slices.ContainsFunc(r.Parts, func(p Part) bool { return p.Kind == ToolCallPart && !results[p.CallID] })
		}
	}
	return false
}

func writePi(_ context.Context, dir string, d *draft) (Saved, error) {
	id := host.UUID()
	now := time.Now().UTC()
	name := strings.NewReplacer(":", "-", ".", "-").Replace(now.Format(milliseconds)) + "_" + id + ".jsonl"
	folder := ""
	if len(find(dir, "*.jsonl")) == 0 && len(find(dir, "*/*.jsonl")) > 0 { // one per project
		folder = "--" + strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(strings.TrimLeft(d.cwd, `/\`)) + "--"
	}
	saved := Saved{Identity: Identity{ID: id}, Path: filepath.Join(dir, folder, name)}
	lines := []any{map[string]any{"type": "session", "version": piFormat, "id": id, "timestamp": now.Format(milliseconds), "cwd": d.cwd}}
	var parent any
	add := func(entry map[string]any, at time.Time) {
		entry["id"], entry["parentId"], entry["timestamp"] = fmt.Sprintf("%08x", len(lines)), parent, at.Format(milliseconds)
		parent = entry["id"]
		lines = append(lines, entry)
	}
	for _, r := range d.records {
		if r.aside {
			add(map[string]any{"type": "custom_message", "customType": transferred, "content": r.text(), "display": true}, r.Time)
		} else {
			add(map[string]any{"type": "message", "message": piMessage(r)}, r.Time)
		}
	}
	if d.title != "" {
		add(map[string]any{"type": "session_info", "name": d.title}, now)
	}
	return saved, createLines(saved.Path, lines)
}

// piMessage returns a record of a draft, which has one result at most.
func piMessage(r Record) map[string]any {
	content := []any{}
	message := map[string]any{"role": string(r.Role), "timestamp": r.Time.UnixMilli()}
	if r.Role == AssistantRole {
		zero := map[string]int{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0}
		message["api"], message["provider"], message["model"], message["stopReason"] = transferred, transferred, transferred, "stop"
		message["usage"] = map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 0, "cost": zero}
	}
	for _, p := range r.Parts {
		switch p.Kind {
		case ToolCallPart:
			message["stopReason"] = "toolUse"
			content = append(content, map[string]any{"type": "toolCall", "id": p.CallID, "name": p.Name, "arguments": p.Input})
			continue
		case ToolResultPart:
			message["role"], message["toolCallId"], message["toolName"], message["isError"] = "toolResult", p.CallID, p.Name, p.Failed
		}
		content = append(content, map[string]any{"type": "text", "text": p.Text})
	}
	message["content"] = content
	return message
}
