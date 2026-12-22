package session

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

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
	if state.Has(6) || state.Has(11) || state.Has(13) {
		prompt = c.compacted(prompt, c.summaries(state))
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
		if json.Unmarshal(c.blobs[hex.EncodeToString(reference)], &m) != nil {
			c.unread("part %x of the checkpoint is missing or cannot be read", reference)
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

// summaries returns the texts that the checkpoint has for what it compacted,
// the latest first.
func (c *cursorReader) summaries(state wire.Message) (texts []string) {
	add := func(reference []byte, field int) {
		m, _ := c.follow(reference)
		if text := strings.TrimSpace(m.String(field)); text != "" {
			texts = append(texts, text)
		}
	}
	if state.Has(6) {
		add(state.Bytes(6), 1)
	}
	for _, reference := range slices.Backward(append(state.All(13), state.All(11)...)) {
		add(reference, 2)
	}
	return texts
}

// compacted adds the compaction and returns the prompt without its summary. The
// prompt has the summary among its messages, but does not tell which one it is.
func (c *cursorReader) compacted(prompt []Record, summaries []string) []Record {
	one := c.summarize(Record{ID: "summary"}, "")
	c.limit("where the summary replaced earlier messages is not stored, so its place among the records is a guess")
	summary := Record{ID: one.ID, Kind: SummaryRecord, Role: UserRole, Synthetic: true, index: -1}
	at, rest := 0, prompt
	if len(summaries) > 0 {
		one.State, one.Summary = ReadableSummary, summaries[0]
		summary.Parts = []Part{{Kind: TextPart, Text: summaries[0]}}
		if i, text := holding(prompt, summaries); i >= 0 {
			one.Summary, summary.Parts = text, prompt[i].Parts
			at, rest = i, slices.Delete(slices.Clone(prompt), i, i+1)
		} else {
			c.limit("the prompt does not hold the summary, so the summary was put first and the messages it replaced can still follow it")
		}
	}
	// The last turn can be unfinished, so it counts by its own records.
	kept := len(rest)
	if last := lastInput(rest); len(c.starts) > 0 && last >= at && c.lastTurnIn(rest[last]) {
		kept, one.at = last, c.starts[len(c.starts)-1]
		one.kept = one.at
	} else {
		c.limit("which messages of the prompt belong to the last turn is not known")
	}
	one.replaced = slices.Insert(slices.Clone(rest[:kept]), at, summary)
	return rest
}

// holding returns the first message that holds one of the summaries, and its text.
func holding(prompt []Record, summaries []string) (int, string) {
	for _, summary := range summaries {
		for i, r := range prompt {
			if strings.Contains(r.text(), summary) {
				return i, r.text()
			}
		}
	}
	return -1, ""
}

// lastTurnIn reports whether a message of the prompt holds the input of the last
// turn.
func (c *cursorReader) lastTurnIn(message Record) bool {
	start := c.starts[len(c.starts)-1]
	input := c.records[start].text()
	return input != "" && strings.Contains(message.text(), input)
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
