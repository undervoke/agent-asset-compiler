package session

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

type claudeRecord struct {
	Type             string
	Subtype          string
	UUID             string `json:"uuid"`
	Parent           string `json:"parentUuid"`
	LogicalParent    string `json:"logicalParentUuid"`
	Sidechain        bool   `json:"isSidechain"`
	Meta             bool   `json:"isMeta"`
	RowSource        string
	CompactSummary   bool   `json:"isCompactSummary"`
	APIError         bool   `json:"isApiErrorMessage"`
	Prompt           string `json:"promptId"`
	ToolUseAssistant string `json:"sourceToolAssistantUUID"`
	Timestamp        time.Time
	CWD              string
	Origin           struct{ Kind string }
	Message          struct {
		ID         string
		Model      string
		StopReason string `json:"stop_reason"`
		Content    json.RawMessage
	}
	Attachment struct {
		Type   string
		Prompt json.RawMessage
		Source string `json:"source_uuid"`
		Mode   string `json:"commandMode"`
	}
	Compact struct {
		Segment struct {
			Head string `json:"headUuid"`
			Tail string `json:"tailUuid"`
		} `json:"preservedSegment"`
		Messages struct {
			Anchor string   `json:"anchorUuid"`
			UUIDs  []string `json:"uuids"`
		} `json:"preservedMessages"`
	} `json:"compactMetadata"`
	Operation   string
	Content     json.RawMessage
	CustomTitle string `json:"customTitle"`
	AgentName   string `json:"agentName"`
	AITitle     string `json:"aiTitle"`
}

func listClaude(ctx context.Context, dir string, limit int) ([]Saved, error) {
	return newest(ctx, find(dir, "projects/*/*.jsonl"), limit, func(path string) (Saved, bool) {
		t, err := readClaude(ctx, dir, "", path)
		if err != nil || len(t.records) == 0 {
			return Saved{}, false
		}
		return t.Saved, true
	})
}

func readClaude(_ context.Context, dir, id, path string) (*transcript, error) {
	path, err := located(dir, path, "projects/*/"+id+".jsonl")
	if err != nil {
		return nil, err
	}
	lines, bad, torn, err := readLines(path)
	if err != nil {
		return nil, err
	}
	t := &transcript{Saved: Saved{Identity: Identity{ID: strings.TrimSuffix(filepath.Base(path), ".jsonl")}, Path: path, UpdatedAt: changed(path)}}
	records := make([]claudeRecord, len(lines))
	var custom, agent, ai string
	places := map[string][]int{} // of each UUID
	leaf := -1
	for i, line := range lines {
		r := &records[i]
		if json.Unmarshal(line, r) != nil {
			bad++
			*r = claudeRecord{}
			continue
		}
		custom, agent, ai = cmp.Or(r.CustomTitle, custom), cmp.Or(r.AgentName, agent), cmp.Or(r.AITitle, ai)
		if r.Type == "queue-operation" {
			t.queue(r.Operation, claudeText(r.Content))
		}
		if r.UUID == "" || r.Sidechain {
			continue
		}
		t.CWD = cmp.Or(t.CWD, r.CWD)
		places[r.UUID] = append(places[r.UUID], i)
		leaf = i
	}
	t.damaged(path, bad, torn)
	for _, i := range claudeBranch(t, records, places, leaf) {
		t.claude(records[i], lines[i])
	}
	t.Title = cmp.Or(custom, agent, ai, t.firstPrompt())
	return t, nil
}

// claudeBranch returns the places of the records on the active branch.
func claudeBranch(t *transcript, records []claudeRecord, places map[string][]int, leaf int) []int {
	parent := func(i int) string { return cmp.Or(records[i].Parent, records[i].LogicalParent) }
	branch := t.ancestry(leaf, places, parent)
	boundary := -1
	for i, r := range slices.Backward(records) {
		if r.Type == "system" && r.Subtype == "compact_boundary" && r.UUID != "" && !r.Sidechain {
			boundary = i
			break
		}
	}
	if boundary >= 0 && claudeLocalTail(records, branch, boundary) {
		leaf := boundary
		on := map[int]bool{boundary: true}
		for i := boundary + 1; i < len(records); i++ {
			if records[i].UUID == "" || records[i].Sidechain {
				continue
			}
			parents := places[parent(i)]
			before := sort.SearchInts(parents, i)
			if before > 0 && on[parents[before-1]] {
				on[i], leaf = true, i
			}
		}
		branch = t.ancestry(leaf, places, parent)
	}
	on, answers := map[int]bool{}, map[string]bool{}
	for _, i := range branch {
		on[i], answers[records[i].Message.ID] = true, true
	}
	// Calls made at once, and their results, are siblings: the branch passes
	// through one of each.
	calls := map[string]bool{}
	for i, r := range records {
		if r.Type == "assistant" && !r.Sidechain && r.Message.ID != "" && answers[r.Message.ID] {
			on[i], calls[r.UUID] = true, true
		}
	}
	for i, r := range records {
		if r.ToolUseAssistant != "" && !r.Sidechain && calls[r.ToolUseAssistant] {
			on[i] = true
		}
	}
	return slices.Sorted(maps.Keys(on))
}

// Queued local commands can finish on the pre-compaction branch. A real new
// input or response after the boundary instead makes that branch active.
func claudeLocalTail(records []claudeRecord, branch []int, boundary int) bool {
	local := false
	for _, i := range branch {
		if i == boundary {
			return false
		}
		if i < boundary {
			continue
		}
		r := records[i]
		switch {
		case r.Type == "system" && r.Subtype == "local_command", r.Type == "user" && claudeLocalCommand(r):
			local = true
		case r.Type == "attachment" && r.Attachment.Type != "queued_command":
		default:
			return false
		}
	}
	return local
}

func claudeLocalCommand(r claudeRecord) bool {
	if r.CompactSummary || !r.Meta && r.RowSource != "local" {
		return false
	}
	text := claudeText(r.Message.Content)
	return strings.HasPrefix(text, "<local-command-") || strings.HasPrefix(text, "<command-name>")
}

var claudeInterruptions = []string{"[Request interrupted by user]", "[Request interrupted by user for tool use]"}

// claude adds one record of the active branch.
func (t *transcript) claude(r claudeRecord, raw json.RawMessage) {
	record := Record{ID: r.UUID, Parent: cmp.Or(r.Parent, r.LogicalParent), Kind: OtherRecord, Turn: t.open(), Time: r.Timestamp, Raw: raw}
	switch {
	case r.Type == "system":
		t.claudeSystem(r, &record)
	case r.Type == "attachment" && r.Attachment.Type == "queued_command":
		record.Kind, record.Role, record.native = MessageRecord, UserRole, r.Attachment.Source
		record.Parts, record.Synthetic = claudeParts(r.Attachment.Prompt), r.Attachment.Mode != "prompt"
		if t.open() == "" {
			t.begin(r.UUID)
		}
		record.Turn = t.last()
	case r.Type == "user" && r.CompactSummary:
		record.Kind, record.Parts = SummaryRecord, claudeParts(r.Message.Content)
		t.claudeSummary(record)
	case r.Type == "user":
		record.Kind, record.Role, record.Parts = MessageRecord, UserRole, claudeParts(r.Message.Content)
		t.claudeUser(r, &record)
	case r.Type == "assistant":
		record.Kind, record.Role, record.Parts, record.Turn = MessageRecord, AssistantRole, claudeParts(r.Message.Content), t.last()
		t.claudeAssistant(r, record)
	}
	t.add(record)
	if r.APIError {
		t.hide() // Claude Code shows the error, and does not send it
	}
	if text := record.text(); strings.HasPrefix(text, "<local-command-stdout>") || strings.HasPrefix(text, "<local-command-stderr>") {
		t.unanswered()
	}
}

func (t *transcript) claudeSystem(r claudeRecord, record *Record) {
	switch {
	case r.Subtype == "compact_boundary":
		record.Kind = CompactionRecord
		one := t.summarize(*record, "") // which comes in a record of its own
		one.at++
		one.anchor, one.Retained = r.Compact.Messages.Anchor, r.Compact.Messages.UUIDs
		if one.Retained == nil && r.Compact.Segment.Tail != "" {
			t.keepSegment(one, r.Compact.Segment.Head, r.Compact.Segment.Tail)
		}
	case strings.Contains(r.Subtype, "compact"):
		t.limit("records of type %s are not interpreted, so the context can hold more than the model gets", r.Subtype)
	case r.Subtype == "local_command":
		t.unanswered()
	}
}

func (t *transcript) claudeSummary(record Record) {
	n := len(t.compactions)
	if n == 0 || t.compactions[n-1].State != UnreadableSummary || strings.TrimSpace(record.text()) == "" {
		return
	}
	one := &t.compactions[n-1]
	one.State, one.Summary, one.at = ReadableSummary, record.text(), len(t.records)+1
	// The retained records follow the summary only when they are anchored to it.
	one.tailFirst = one.anchor != record.ID && one.anchor != ""
}

func (t *transcript) claudeUser(r claudeRecord, record *Record) {
	switch {
	case slices.ContainsFunc(record.Parts, func(p Part) bool { return p.Kind == ToolResultPart }):
		record.Role, record.Turn = ToolRole, t.last()
		t.settle(InProgress)
		return
	case slices.Contains(claudeInterruptions, record.text()):
		record.Synthetic, record.Turn = true, t.last()
		t.settle(Interrupted)
		return
	}
	record.Synthetic = r.Meta || r.Origin.Kind != "" && r.Origin.Kind != "human"
	switch {
	case r.Prompt != "" && r.Prompt == t.prompt:
		t.settle(InProgress)
		record.Turn = t.last()
	case r.Prompt != "" || !r.Meta:
		t.begin(cmp.Or(r.Prompt, r.UUID))
		record.Turn = t.last()
	}
	t.prompt = cmp.Or(r.Prompt, t.prompt)
}

func (t *transcript) claudeAssistant(r claudeRecord, record Record) {
	switch {
	case r.APIError:
		t.settle(Failed)
	case r.Message.Model == "<synthetic>":
		// It fills the place of an answer that never came.
	case r.Message.StopReason == "tool_use", slices.ContainsFunc(record.Parts, func(p Part) bool { return p.Kind == ToolCallPart }):
		t.settle(InProgress)
	default:
		t.settle(Completed)
	}
}

// unanswered ends a turn that ran a command of the harness and no model.
func (t *transcript) unanswered() {
	turn := t.open()
	if turn != "" && !slices.ContainsFunc(t.records, func(r Record) bool { return r.Turn == turn && r.Role == AssistantRole }) {
		t.settle(Completed)
	}
}

// keepSegment records the preserved range and any break in its parent chain.
func (t *transcript) keepSegment(one *compaction, head, tail string) {
	for id := tail; id != ""; {
		i, found := t.after(id)
		if !found {
			one.missing = append(one.missing, "retained segment is missing record "+id)
			break
		}
		one.Retained = append(one.Retained, id)
		if id == head {
			break
		}
		id = t.records[i-1].Parent
		if id == "" && head != "" {
			one.missing = append(one.missing, "retained segment does not reach its first record "+head)
		}
	}
	slices.Reverse(one.Retained)
}

// queue follows the inputs that wait in a session.
func (t *transcript) queue(operation, text string) {
	switch operation {
	case "enqueue":
		t.queued = append(t.queued, text)
	case "dequeue":
		t.queued = t.queued[min(1, len(t.queued)):]
	case "remove":
		if i := slices.Index(t.queued, text); i >= 0 {
			t.queued = slices.Delete(t.queued, i, i+1)
		}
	case "popAll":
		t.queued = nil
	}
}

func claudeText(content json.RawMessage) string { return Record{Parts: claudeParts(content)}.text() }

// claudeParts reads the content of a message of the Anthropic API. Pi and the
// Cursor SDK name some of the blocks otherwise.
func claudeParts(content json.RawMessage) (parts []Part) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		if text == "" {
			return nil
		}
		return []Part{{Kind: TextPart, Text: text}}
	}
	var blocks []struct {
		Type, Text, Thinking, ID, Name string
		Input                          json.RawMessage
		ToolUseID                      string `json:"tool_use_id"`
		Content                        json.RawMessage
		IsError                        bool `json:"is_error"`
		Source                         struct {
			MediaType string `json:"media_type"`
		}
		// Pi
		Arguments json.RawMessage
		MimeType  string
		// Cursor SDK
		ToolCallID string `json:"toolCallId"`
		ToolName   string `json:"toolName"`
		Args       json.RawMessage
		Result     json.RawMessage
	}
	if json.Unmarshal(content, &blocks) != nil {
		return nil
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, Part{Kind: TextPart, Text: b.Text})
		case "thinking", "redacted_thinking", "reasoning", "redacted-reasoning":
			parts = append(parts, Part{Kind: ReasoningPart, Text: cmp.Or(b.Thinking, b.Text)})
		case "tool_use", "toolCall", "tool-call":
			input := b.Input
			for _, other := range []json.RawMessage{b.Arguments, b.Args} {
				if input == nil {
					input = other
				}
			}
			parts = append(parts, Part{Kind: ToolCallPart, CallID: cmp.Or(b.ID, b.ToolCallID), Name: cmp.Or(b.Name, b.ToolName), Input: input})
		case "tool_result", "tool-result":
			result := b.Content
			if result == nil {
				result = b.Result
			}
			parts = append(parts, resultParts(cmp.Or(b.ToolUseID, b.ToolCallID), b.ToolName, result, b.IsError)...)
		default:
			parts = append(parts, Part{Kind: AttachmentPart, Name: cmp.Or(b.Source.MediaType, b.MimeType, b.Name, b.Type)})
		}
	}
	return parts
}

// resultParts returns the result of a call, followed by what it holds beside
// text.
func resultParts(call, name string, content json.RawMessage, failed bool) []Part {
	result := Part{Kind: ToolResultPart, CallID: call, Name: name, Failed: failed}
	parts := []Part{{}}
	var texts []string
	inner := claudeParts(content)
	for _, p := range inner {
		if p.Kind == TextPart {
			texts = append(texts, p.Text)
		} else {
			p.CallID = call
			parts = append(parts, p)
		}
	}
	result.Text = strings.Join(texts, "\n")
	if inner == nil && len(content) > 0 && !slices.Contains([]string{"null", `""`, "[]"}, string(content)) {
		result.Text = string(content)
	}
	parts[0] = result
	return parts
}

var notAlphanumeric = regexp.MustCompile(`[^a-zA-Z0-9]`)

// claudeVersion is written into each record, which Claude Code expects to name
// the version that wrote it.
const claudeVersion = "2.1.354"

func writeClaude(_ context.Context, dir string, d *draft) (Saved, error) {
	id := host.UUID()
	// Claude Code shortens a longer name, and finds a session by its ID in any
	// project.
	project := notAlphanumeric.ReplaceAllString(d.cwd, "-")
	saved := Saved{Identity: Identity{ID: id}, Path: filepath.Join(dir, "projects", project[:min(len(project), 200)], id+".jsonl")}
	var lines []any
	var parent any
	add := func(kind string, r Record, message map[string]any) {
		uuid := host.UUID()
		lines = append(lines, map[string]any{
			"type": kind, "message": message, "uuid": uuid, "parentUuid": parent, "timestamp": r.Time.Format(milliseconds), "isMeta": r.aside,
			"isSidechain": false, "userType": "external", "cwd": d.cwd, "sessionId": id, "version": claudeVersion,
		})
		parent = uuid
	}
	for _, r := range d.records {
		content := []any{}
		reason := "end_turn"
		for _, p := range r.Parts {
			switch p.Kind {
			case TextPart:
				content = append(content, map[string]any{"type": "text", "text": p.Text})
			case ToolCallPart:
				reason = "tool_use"
				content = append(content, map[string]any{"type": "tool_use", "id": p.CallID, "name": p.Name, "input": p.Input})
			case ToolResultPart:
				content = append(content, map[string]any{"type": "tool_result", "tool_use_id": p.CallID, "content": p.Text, "is_error": p.Failed})
			}
		}
		if r.Role != AssistantRole {
			add("user", r, map[string]any{"role": "user", "content": content})
			continue
		}
		add("assistant", r, map[string]any{
			"id": "msg_" + strings.ReplaceAll(host.UUID(), "-", ""), "type": "message", "role": "assistant", "model": transferred,
			"content": content, "stop_reason": reason, "stop_sequence": nil,
			"usage": map[string]int{"input_tokens": 0, "output_tokens": 0, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
		})
	}
	if d.title != "" {
		lines = append(lines, map[string]any{"type": "custom-title", "customTitle": d.title, "sessionId": id})
	}
	return saved, createLines(saved.Path, lines)
}
