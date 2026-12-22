package session

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/internal/wire"
)

// The files of a JsonlLocalAgentStore.
const (
	cursorAgents      = "agents.ndjson"
	cursorRuns        = "runs.ndjson"
	cursorCheckpoints = "checkpoints.ndjson"
)

type cursorAgent struct {
	AgentID          string `json:"agentId"`
	CWD              string
	Name             string
	UpdatedAt        float64 `json:"updatedAt"`
	LatestCheckpoint cursorCheckpoint
}

type cursorCheckpoint struct {
	Root string `json:"rootBlobId"`
}

func (a cursorAgent) saved(dir string) Saved {
	return Saved{Identity: Identity{ID: a.AgentID}, Path: filepath.Join(dir, cursorAgents), Title: a.Name, CWD: a.CWD, UpdatedAt: millis(int64(a.UpdatedAt))}
}

// cursorLines decodes one file of the store. One that does not exist is empty,
// and like the SDK it leaves out a torn last line.
func cursorLines[T any](dir, name string) (list []T, err error) {
	lines, bad, _, err := readLines(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for _, line := range lines {
		var one T
		if json.Unmarshal(line, &one) != nil {
			bad++
			continue
		}
		list = append(list, one)
	}
	if err == nil && bad > 0 {
		err = fmt.Errorf("%d records of %s could not be read", bad, filepath.Join(dir, name))
	}
	return list, err
}

func listCursor(_ context.Context, dir string, limit int) ([]Saved, error) {
	agents, err := cursorLines[cursorAgent](dir, cursorAgents)
	var list []Saved
	for _, a := range agents {
		list = append(list, a.saved(dir))
	}
	return latest(list, limit), err
}

func readCursor(_ context.Context, dir, id, path string) (*transcript, error) {
	if path != "" {
		return nil, errors.New("the Cursor SDK keeps all agents in the same files; select one by its ID")
	}
	agents, err := cursorLines[cursorAgent](dir, cursorAgents)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(agents, func(a cursorAgent) bool { return a.AgentID == id })
	if at < 0 {
		return nil, ErrNotFound
	}
	c := cursorReader{transcript: &transcript{Saved: agents[at].saved(dir)}, blobs: map[string][]byte{}, results: map[string]Part{}, calls: map[string]Part{}}
	c.limit("Cursor publishes no format for its store, so this reading follows the SDK 1.5.2 and 1.6.1")
	root := agents[at].LatestCheckpoint.Root
	if root == "" {
		return c.transcript, nil
	}
	if err := c.load(dir); err != nil {
		return nil, err
	}
	data, found := c.blobs[root]
	state, err := wire.Parse(data)
	if !found || err != nil {
		return nil, fmt.Errorf("the checkpoint of agent %s cannot be read", id)
	}
	c.read(state)
	c.position, c.since = root, func(position string) (int, string) { return c.sinceCheckpoint(position, state.All(8)) }
	if err := c.settleRuns(dir, root); err != nil {
		return nil, err
	}
	c.Title = cmp.Or(c.Title, c.firstPrompt())
	return c.transcript, nil
}

type cursorReader struct {
	*transcript
	blobs map[string][]byte
	// What the model gets names tools and holds their results as text, which the
	// turns do in a message per tool.
	calls, results map[string]Part
	// starts are the indexes of the first record of each turn.
	starts []int
}

// load reads the parts of the checkpoints of the agent.
func (c *cursorReader) load(dir string) error {
	blobs, err := cursorLines[struct {
		AgentID string `json:"agentId"`
		BlobID  string `json:"blobId"`
		Data    []byte `json:"dataBase64"`
	}](dir, cursorCheckpoints)
	if err != nil {
		return err
	}
	for _, b := range blobs {
		if b.AgentID == c.ID {
			c.blobs[b.BlobID] = b.Data
		}
	}
	return nil
}

// settleRuns takes the outcome of the last turn from the run that made it.
func (c *cursorReader) settleRuns(dir, root string) error {
	runs, err := cursorLines[struct {
		AgentID string `json:"agentId"`
		Turn    int    `json:"turnNumber"`
		Status  string
		Start   cursorCheckpoint `json:"startCheckpointRef"`
		Latest  cursorCheckpoint `json:"latestCheckpointRef"`
	}](dir, cursorRuns)
	if err != nil {
		return err
	}
	// A run says how it ended even when nothing of it was stored, so it counts
	// only when it wrote the checkpoint.
	for _, r := range runs {
		if r.AgentID != c.ID || r.Latest.Root != root || r.Start.Root == root {
			continue
		}
		switch r.Status {
		case "error", "expired":
			c.settle(Failed)
		case "cancelled":
			c.settle(Interrupted)
		}
	}
	return nil
}

// follow returns the message a reference points to.
func (c *cursorReader) follow(reference []byte) (m wire.Message, found bool) {
	data, found := c.blobs[hex.EncodeToString(reference)]
	m, err := wire.Parse(data)
	if !found || err != nil {
		c.unread("part %x of the checkpoint is missing or cannot be read", reference)
		return nil, false
	}
	return m, true
}

// sinceCheckpoint returns the first record that came after an earlier
// checkpoint. The turns have no lasting place: only when the later checkpoint
// begins with the very turns of the earlier one is it known what was added.
func (c *cursorReader) sinceCheckpoint(root string, turns [][]byte) (int, string) {
	data, found := c.blobs[root]
	state, err := wire.Parse(data)
	if !found || err != nil {
		return 0, "the checkpoint of the reference is not stored any more"
	}
	before := state.All(8)
	if len(before) > len(turns) || !slices.EqualFunc(before, turns[:len(before)], bytes.Equal) {
		return 0, "the turns from before the reference were rewritten, so what came after it is not known"
	}
	if len(before) == len(turns) {
		return len(c.records), ""
	}
	return c.starts[len(before)], ""
}

func (c *cursorReader) read(state wire.Message) {
	prompt := c.prompt(state.All(1))
	for i, reference := range state.All(8) {
		c.turnOf(i, reference)
	}
	if summaries := c.summaries(state); len(summaries) > 0 {
		prompt = c.compacted(prompt, summaries)
	}
	c.compare(prompt)
}

// prompt returns the messages that the model gets.
func (c *cursorReader) prompt(references [][]byte) (prompt []Record) {
	for i, reference := range references {
		var m struct {
			Role    Role
			Content json.RawMessage
		}
		if json.Unmarshal(c.blobs[hex.EncodeToString(reference)], &m) != nil || m.Role == "" {
			missing := fmt.Sprintf("prompt message %x is missing or cannot be read", reference)
			c.contextMissing = append(c.contextMissing, missing)
			c.unread("%s", missing)
			continue
		}
		r := Record{ID: fmt.Sprintf("prompt#%d", i), Kind: MessageRecord, Role: m.Role, Parts: claudeParts(m.Content), index: -1}
		for _, p := range r.Parts {
			switch p.Kind {
			case ToolCallPart:
				c.calls[p.CallID] = p
			case ToolResultPart:
				c.results[p.CallID] = p
			}
		}
		prompt = append(prompt, r)
	}
	return prompt
}

type cursorSummary struct {
	id, text string
}

// summaries returns the checkpoint's summary references, latest first.
func (c *cursorReader) summaries(state wire.Message) (summaries []cursorSummary) {
	add := func(reference []byte, field int) {
		m, _ := c.follow(reference)
		summaries = append(summaries, cursorSummary{"summary:" + hex.EncodeToString(reference), strings.TrimSpace(m.String(field))})
	}
	if state.Has(6) {
		add(state.Bytes(6), 1)
	}
	for _, reference := range slices.Backward(append(state.All(13), state.All(11)...)) {
		add(reference, 2)
	}
	return summaries
}

// compacted adds the compaction and returns the prompt without its summary. The
// prompt has the summary among its messages, but does not tell which one it is.
func (c *cursorReader) compacted(prompt []Record, summaries []cursorSummary) []Record {
	from, matched := holding(prompt, summaries)
	one := c.summarize(Record{ID: from.id}, "")
	c.limit("where the summary replaced earlier messages is not stored, so its place among the records is a guess")
	summary := Record{ID: one.ID, Kind: SummaryRecord, Role: UserRole, Synthetic: true, index: -1}
	at, rest := 0, prompt
	if from.text != "" {
		one.State, one.Summary = ReadableSummary, from.text
		summary.Parts = []Part{{Kind: TextPart, Text: from.text}}
		if matched >= 0 {
			one.Summary, summary.Parts = prompt[matched].text(), prompt[matched].Parts
			at, rest = matched, slices.Delete(slices.Clone(prompt), matched, matched+1)
		} else {
			c.limit("the prompt does not hold the summary, so the summary was put first and the messages it replaced can still follow it")
		}
	}
	// Use the prompt bytes for the last turn too. The turn history tells
	// whether to include that suffix, but need not hold everything it contains.
	if last := lastInput(rest); len(c.starts) > 0 && last >= at && c.lastTurnIn(rest[last]) {
		one.kept = c.starts[len(c.starts)-1]
		c.restoreInputID(rest, last, one.kept)
		for i := last; i < len(rest); i++ {
			rest[i].Turn = c.records[one.kept].Turn
		}
	} else {
		c.limit("which messages of the prompt belong to the last turn is not known")
	}
	one.replaced = slices.Insert(slices.Clone(rest), at, summary)
	return rest
}

// holding finds the summary reflected in the prompt, or uses the latest readable reference.
func holding(prompt []Record, summaries []cursorSummary) (cursorSummary, int) {
	fallback := summaries[0]
	for _, summary := range summaries {
		if summary.text == "" {
			continue
		}
		if fallback.text == "" {
			fallback = summary
		}
		for i, r := range prompt {
			if strings.Contains(r.text(), summary.text) {
				return summary, i
			}
		}
	}
	return fallback, -1
}

// lastTurnIn reports whether a message of the prompt holds the input of the last
// turn.
func (c *cursorReader) lastTurnIn(message Record) bool {
	start := c.starts[len(c.starts)-1]
	input := c.records[start].text()
	return input != "" && strings.Contains(message.text(), input)
}

// restoreInputID ties a retained prompt to its saved input for retry exclusion.
// A wrapper that merely contains the input can place the turn, but cannot
// establish that removing the whole prompt message would remove only that input.
func (c *cursorReader) restoreInputID(prompt []Record, last, start int) {
	input := c.records[start]
	text := input.text()
	needle := strings.TrimSpace(text)
	if len(c.contextMissing) != 0 || needle == "" || prompt[last].text() != text ||
		slices.ContainsFunc(prompt[last].Parts, func(p Part) bool { return p.Kind != TextPart }) {
		return
	}
	if slices.ContainsFunc(c.records[:start], func(r Record) bool { return r.Role == UserRole && r.says(text) }) {
		return
	}
	for i, r := range prompt {
		if i != last && (r.ID == input.ID || r.Role == UserRole && strings.Contains(r.text(), needle)) {
			return
		}
	}
	prompt[last].ID = input.ID
}

func lastInput(records []Record) int {
	for i, r := range slices.Backward(records) {
		if r.Role == UserRole {
			return i
		}
	}
	return -1
}

// compare reports inputs that only the prompt has. The others can stand in it
// within text of Cursor.
func (c *cursorReader) compare(prompt []Record) {
	var inputs []string
	for _, r := range c.records {
		if text := r.text(); r.Role == UserRole && text != "" {
			inputs = append(inputs, text)
		}
	}
	strange := 0
	for _, r := range prompt {
		if r.Role != UserRole {
			continue
		}
		if at := slices.IndexFunc(inputs, func(text string) bool { return strings.Contains(r.text(), text) }); at >= 0 {
			inputs = inputs[at+1:]
		} else {
			strange++
		}
	}
	if strange > 0 {
		c.unread("the prompt has %d inputs that no turn has, which can be from Cursor itself or from the user", strange)
	}
}

func (c *cursorReader) turnOf(i int, reference []byte) {
	id := fmt.Sprintf("turn#%d", i)
	c.starts = append(c.starts, len(c.records))
	turn, found := c.follow(reference)
	if !found {
		c.add(Record{ID: id, Kind: OtherRecord, Raw: encode(map[string]string{"missing": hex.EncodeToString(reference)})})
		return
	}
	if !turn.Has(1) {
		c.begin(id)
		c.add(Record{ID: id, Kind: OtherRecord, Turn: id, Raw: c.raw(turn, reference)})
		c.settle(Completed)
		c.limit("turn %d is a shell command of the user, which is not interpreted", i)
		return
	}
	agent := turn.Sub(1)
	input, _ := c.follow(agent.Bytes(1))
	id = cmp.Or(input.String(2), agent.String(10), id)
	record := Record{ID: id, Kind: MessageRecord, Role: UserRole, Synthetic: input.Uint(5) != 0, Turn: id, Time: millis(int64(input.Uint(25))), Raw: c.raw(input, agent.Bytes(1))}
	text := input.String(1)
	if text == "" && input.Has(18) {
		text = string(c.blobs[hex.EncodeToString(input.Bytes(18))])
	}
	record.Parts = []Part{{Kind: TextPart, Text: text}}
	if record.Synthetic && !agent.Has(2) {
		record.Turn = "" // nobody asked for an answer
	} else {
		c.begin(id)
	}
	c.add(record)
	for n, reference := range agent.All(2) {
		c.step(fmt.Sprintf("%s/%d", id, n), id, reference)
	}
}

func (c *cursorReader) raw(m wire.Message, reference []byte) json.RawMessage {
	return encode(map[string]any{"fields": m.Numbers(), "data": c.blobs[hex.EncodeToString(reference)]})
}

// step adds what the model said or did.
func (c *cursorReader) step(id, turn string, reference []byte) {
	step, _ := c.follow(reference)
	record := Record{ID: id, Kind: MessageRecord, Role: AssistantRole, Turn: turn, Raw: c.raw(step, reference)}
	switch {
	case step.Has(1):
		record.Parts = []Part{{Kind: TextPart, Text: step.Sub(1).String(1)}}
		record.Time = millis(int64(step.Sub(1).Uint(2)))
		c.settle(Completed)
	case step.Has(3):
		record.Parts = []Part{{Kind: ReasoningPart, Text: step.Sub(3).String(1)}}
	case step.Has(2):
		record.Parts = c.tool(step.Sub(2))
		record.Time = millis(int64(step.Sub(2).Uint(59)))
		c.settle(InProgress)
	}
	if record.Parts == nil {
		record.Kind = OtherRecord
	}
	c.add(record)
}

// tool returns a call and, once it has ended, its result.
func (c *cursorReader) tool(tool wire.Message) []Part {
	if len(tool) == 0 {
		c.limit("a tool call is empty or cannot be read")
		return nil
	}
	id := tool.String(57)
	shell := tool.Sub(1)
	args := shell.Sub(1)
	id = cmp.Or(id, args.String(4))
	call, known := c.calls[id]
	result, ended := c.results[id]
	switch {
	case known:
	case tool.Has(1):
		call = Part{Kind: ToolCallPart, CallID: id, Name: "shell", Input: encode(map[string]string{"command": args.String(1), "working_directory": args.String(2)})}
	default:
		call = Part{Kind: ToolCallPart, CallID: id, Name: fmt.Sprintf("tool %d", slices.Min(tool.Numbers()))}
		c.limit("call %s is of a tool whose arguments and result are not interpreted", id)
	}
	if shell.Has(2) {
		outcome := shell.Sub(2)
		if !ended {
			output := append(outcome.Sub(1), outcome.Sub(2)...)
			result = Part{Kind: ToolResultPart, CallID: id, Name: "shell", Text: output.String(5) + output.String(6)}
		}
		// The prompt has the text alone.
		result.Failed, ended = !outcome.Has(1), true
		if result.Failed && !outcome.Has(2) {
			c.limit("why call %s did not run to its end is not interpreted", id)
		}
	} else if !tool.Has(1) {
		c.limit("whether calls of tools other than the shell failed is not interpreted")
	}
	if !ended {
		return []Part{call}
	}
	return []Part{call, result}
}

// cursorWriter collects the blobs of an agent and the references between them.
type cursorWriter struct {
	id, cwd string
	blobs   []any
	stored  map[string]bool
	results map[string]Part

	draft *draft

	prompt, turns []byte // the fields of the checkpoint
	input, steps  []byte // those of the last turn
}

// put stores a blob and returns the reference to it.
func (w *cursorWriter) put(data ...[]byte) []byte {
	blob := bytes.Join(data, nil)
	sum := sha256.Sum256(blob)
	if name := hex.EncodeToString(sum[:]); !w.stored[name] {
		w.stored[name] = true
		w.blobs = append(w.blobs, map[string]any{"agentId": w.id, "blobId": name, "dataBase64": blob})
	}
	return sum[:]
}

// flush ends the last turn.
func (w *cursorWriter) flush() {
	if w.input != nil {
		w.turns = append(w.turns, wire.Bytes(8, w.put(wire.Bytes(1, w.input, w.steps)))...)
	}
	w.input, w.steps = nil, nil
}

// message adds what the model gets of a record.
func (w *cursorWriter) message(r Record) {
	content := []any{}
	for _, p := range r.Parts {
		switch p.Kind {
		case TextPart:
			content = append(content, map[string]any{"type": "text", "text": p.Text})
		case ToolCallPart:
			content = append(content, map[string]any{"type": "tool-call", "toolCallId": p.CallID, "toolName": p.Name, "args": p.Input})
		case ToolResultPart:
			content = append(content, map[string]any{"type": "tool-result", "toolCallId": p.CallID, "toolName": p.Name, "result": w.result(p)})
		}
	}
	w.prompt = append(w.prompt, wire.Bytes(1, w.put(encode(map[string]any{"role": r.Role, "content": content})))...)
}

// result returns what the model gets of a call, which has no mark for a failure.
func (w *cursorWriter) result(p Part) string {
	const mark = "[This call failed.]\n"
	if !p.Failed || p.Text == noResult {
		return p.Text
	}
	w.draft.changed("failed results, which the model can tell only by a note in their text")
	return mark + strings.TrimPrefix(p.Text, mark)
}

// step adds what the SDK shows of a record.
func (w *cursorWriter) step(r Record) {
	switch text := r.text(); {
	case r.Role == UserRole:
		w.flush()
		id := host.UUID()
		message := append(wire.String(1, text), wire.String(2, id)...)
		if r.aside {
			message = append(message, wire.Uint(5, 1)...) // simulated
		}
		w.input = append(wire.Bytes(1, w.put(message)), wire.String(10, id)...)
		return
	case r.Role == AssistantRole && text != "":
		w.steps = append(w.steps, wire.Bytes(2, w.put(wire.Bytes(1, wire.String(1, text))))...)
	}
	for _, p := range r.Parts {
		if p.Kind != ToolCallPart {
			continue
		}
		// The SDK has a message for each of its own tools. The shell one can show
		// the call and the result of any.
		command := append(wire.String(1, p.Name+" "+string(p.Input)), wire.String(2, w.cwd)...)
		w.draft.changed("tool calls, which the Cursor SDK shows as shell commands")
		outcome, result := 1, w.results[p.CallID]
		if result.Failed {
			outcome = 2
		}
		shell := wire.Bytes(1, wire.Bytes(1, command, wire.String(4, p.CallID)), wire.Bytes(2, wire.Bytes(outcome, command, wire.String(5, result.Text))))
		w.steps = append(w.steps, wire.Bytes(2, w.put(wire.Bytes(2, shell, wire.String(57, p.CallID))))...)
	}
}

func writeCursor(_ context.Context, dir string, d *draft) (Saved, error) {
	w := cursorWriter{draft: d, id: "agent-" + host.UUID(), cwd: d.cwd, stored: map[string]bool{}, results: map[string]Part{}}
	saved := Saved{Identity: Identity{ID: w.id}, Path: filepath.Join(dir, cursorAgents)}
	d.unverified = append(d.unverified,
		"whether the Cursor service accepts a history that it did not write; only a local stand-in for it was tested",
		"that no process of the Cursor SDK wrote to the store meanwhile; it rewrites whole files and would drop the new session")
	// The SDK leaves out a torn last line, but opens no agent once another line
	// follows it.
	for _, name := range []string{cursorAgents, cursorCheckpoints} {
		_, bad, torn, err := readLines(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return saved, err
		}
		if bad > 0 || torn {
			return saved, fmt.Errorf("%s has an incomplete record, so nothing was added to the store", filepath.Join(dir, name))
		}
	}
	for _, r := range d.records {
		if r.Role == ToolRole {
			w.results[r.Parts[0].CallID] = r.Parts[0]
		}
	}
	for _, r := range d.records {
		w.message(r)
		w.step(r)
	}
	w.flush()
	root := hex.EncodeToString(w.put(w.prompt, w.turns))
	now := time.Now().UnixMilli()
	agent := []any{map[string]any{
		"agentId": w.id, "cwd": d.cwd, "status": "idle", "activeRunId": nil, "name": d.title, "createdAt": now, "updatedAt": now, "sdkMetadata": map[string]any{},
		"latestCheckpoint": map[string]any{"schemaVersion": 1, "rootBlobId": root},
	}}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return saved, err
	}
	// The agent comes last, so that it never lacks a part.
	if err := appendLines(filepath.Join(dir, cursorCheckpoints), w.blobs); err != nil {
		return saved, err
	}
	if err := appendLines(filepath.Join(dir, cursorAgents), agent); err != nil {
		return saved, errPartial{fmt.Errorf("the messages of agent %s are stored, but not the agent: %w", w.id, err)}
	}
	return saved, nil
}

// errPartial reports a failure that left something in the store.
type errPartial struct{ error }

// appendLines adds to a file that others own. The last line can lack its end,
// and the SDK skips an empty one.
func appendLines(path string, values []any) error {
	content, err := jsonLines(values)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if n, err := file.Write(append([]byte{'\n'}, content...)); err != nil {
		if n > 0 {
			return errPartial{err}
		}
		return err
	}
	return file.Close()
}
