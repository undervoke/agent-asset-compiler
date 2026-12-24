package session

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Selection names a saved session and how much of it counts.
type Selection struct {
	Store Store  `json:"store"`
	ID    string `json:"id,omitempty"`
	// Path is the file of the session, for a caller that has it instead of the
	// ID. OpenCode and the Cursor SDK keep all sessions in the same files, so
	// they need the ID.
	Path string `json:"path,omitempty"`
	// Unfinished also takes the turns that failed, were interrupted or are in
	// progress. Without it only completed turns count.
	Unfinished bool `json:"unfinished,omitempty"`
	// Retry is an input that the caller will send again, to leave out of the
	// context.
	Retry *Input `json:"retry,omitempty"`
}

// Input identifies one input that the caller sent. The text alone never does:
// an earlier prompt can have the same.
type Input struct {
	// ID is the one it was sent with, if the harness keeps it: the UUID of a
	// message to Claude Code, or the ID that OpenCode returned.
	ID string `json:"id,omitempty"`
	// Before is where the session stood right before the input, from Mark.
	Before *Reference `json:"before,omitempty"`
	// Text is exactly what was sent, with everything the caller wrapped it in.
	Text string `json:"text,omitempty"`
}

// Reference is a point in a saved session. Position means something only to
// the adapter that made it.
type Reference struct {
	Position string `json:"position,omitempty"`
	// New stands for a session that has nothing stored yet, which Mark cannot
	// tell from one that it did not find.
	New bool `json:"new,omitempty"`
}

// Conversation is what a store holds of the active branch of a session.
type Conversation struct {
	Saved
	Turns []Turn `json:"turns"`
	// Records are the stored evidence of the selected turns, and of what lies
	// between turns, in order. They include what a compaction has replaced
	// since.
	Records     []Record     `json:"records"`
	Compactions []Compaction `json:"compactions"`
	Context     Context      `json:"context"`
	// Retry tells what became of the input of the selection.
	Retry *Retry `json:"retry,omitempty"`
	// Limits are what this reading could not interpret or guarantee.
	Limits []string `json:"limits"`
}

// Turn runs from an input to its outcome. An input that arrives while a turn
// is running joins it.
type Turn struct {
	ID    string    `json:"id"`
	State TurnState `json:"state"`
}

type TurnState string

const (
	Completed   TurnState = "completed"
	Failed      TurnState = "failed"
	Interrupted TurnState = "interrupted"
	// InProgress is a last turn without a stored outcome: it runs, or its
	// process ended before it could store one. Only Connect can tell.
	InProgress TurnState = "in_progress"
)

// Record is one message, compaction or other entry that the harness stored.
type Record struct {
	// ID is that of the harness, where it stores one.
	ID     string     `json:"id"`
	Parent string     `json:"parent,omitempty"`
	Kind   RecordKind `json:"kind"`
	Role   Role       `json:"role,omitempty"`
	// Synthetic is an input that the user did not write: another program or the
	// harness did.
	Synthetic bool      `json:"synthetic,omitempty"`
	Turn      string    `json:"turn,omitempty"`
	Time      time.Time `json:"time,omitzero"`
	Parts     []Part    `json:"parts,omitempty"`
	// Raw is the stored record: the JSON of the harness, or for a row of a
	// database an object of its columns, with binary ones in base64. A record
	// of a Context has none; the one with its ID in Records does.
	Raw json.RawMessage `json:"raw,omitempty"`

	index int // in the transcript, or -1
	// native is the ID it was sent with, where that is not ID.
	native string
	// aside marks an input of a draft that belongs to no turn, so that it stays
	// when a turn after it does not complete.
	aside bool
}

type RecordKind string

const (
	MessageRecord    RecordKind = "message"
	CompactionRecord RecordKind = "compaction"
	// SummaryRecord stands in a Context for what a compaction replaced.
	SummaryRecord RecordKind = "summary"
	// OtherRecord is bookkeeping of the harness, or an entry that APK does not
	// interpret.
	OtherRecord RecordKind = "other"
)

type Role string

const (
	UserRole      Role = "user"
	AssistantRole Role = "assistant"
	ToolRole      Role = "tool"
	// SystemRole is what the harness tells the model about itself and its
	// environment, whatever role it has on the wire.
	SystemRole Role = "system"
)

// Part is one piece of a message.
type Part struct {
	Kind PartKind `json:"kind"`
	// Text is empty for reasoning that only the provider can read.
	Text string `json:"text,omitempty"`
	// Name is that of the tool, by the name its harness has for it, or of the
	// attachment.
	Name string `json:"name,omitempty"`
	// CallID links a result to its call.
	CallID string          `json:"call_id,omitempty"`
	Input  json.RawMessage `json:"input,omitempty"`
	Failed bool            `json:"failed,omitempty"`
}

type PartKind string

const (
	TextPart       PartKind = "text"
	ReasoningPart  PartKind = "reasoning"
	AttachmentPart PartKind = "attachment"
	ToolCallPart   PartKind = "tool_call"
	ToolResultPart PartKind = "tool_result"
)

// Compaction is a point where the harness replaced the context before it.
type Compaction struct {
	// ID is that of its record.
	ID      string       `json:"id"`
	Turn    string       `json:"turn,omitempty"`
	Time    time.Time    `json:"time,omitzero"`
	State   SummaryState `json:"state"`
	Summary string       `json:"summary,omitempty"`
	// Retained are the records kept beside the summary, in the order in which
	// the model gets them.
	Retained []string `json:"retained,omitempty"`
}

type SummaryState string

const (
	// NoSummary means that nothing was compacted.
	NoSummary SummaryState = "none"
	// ReadableSummary is one whose text is stored.
	ReadableSummary SummaryState = "readable"
	// UnreadableSummary is one that only the provider can read, or whose text
	// is missing.
	UnreadableSummary SummaryState = "unreadable"
)

// Context is what the model would get next of the selected turns, in its
// order, without what the harness adds to every request.
type Context struct {
	Records []Record `json:"records"`
	// Summary is unreadable when a compaction replaced earlier records with
	// something that cannot be read. Records then lacks what it stood for.
	Summary SummaryState `json:"summary"`
	// Compaction is the ID of the one that the context starts from.
	Compaction string `json:"compaction,omitempty"`
	// Missing names parts of this effective context that could not be restored.
	Missing []string `json:"missing,omitempty"`
}

// Retry is what became of an input that the caller will send again.
type Retry struct {
	Outcome RetryOutcome `json:"outcome"`
	// Record is the ID of the stored input.
	Record string `json:"record,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type RetryOutcome string

const (
	// Excluded means that the context lacks this one input and keeps the work
	// that followed it.
	Excluded RetryOutcome = "excluded"
	// NotStored means that the store lacks the input. A harness that was killed
	// can have acted on it before it stored either.
	NotStored RetryOutcome = "not_stored"
	// Indeterminate means that neither can be shown. The context is unchanged.
	Indeterminate RetryOutcome = "indeterminate"
)

// transcript is the active branch of a session as its adapter read it.
type transcript struct {
	Saved
	records     []Record
	turns       []Turn
	compactions []compaction
	limits      []string
	// gap is the first part that could not be read, where an input could be.
	gap string
	// contextMissing records losses in the stored model prompt itself.
	contextMissing []string
	// position is what Mark returns, unless that is the last record, and since
	// finds the first record after it, or tells why it cannot.
	position string
	since    func(position string) (from int, reason string)
	// hidden are the IDs of messages that the model does not get.
	hidden map[string]bool
	// edited are the parts that the model gets instead of the stored ones.
	edited map[string][]Part
	// queued are the texts of inputs that the harness took but did not add.
	queued []string
	taken  map[string]bool
	// loose is one more than the index of the first input since the last turn
	// that has not started another, or 0.
	loose int
	// prompt is the latest prompt ID of Claude Code.
	prompt string
	// compacting is the turn of a command that only compacts.
	compacting string
}

type compaction struct {
	Compaction
	at int // the index of its record, or of the first one after it
	// kept is the index of the first record that the summary does not cover.
	kept int
	// replaced is the context that a harness stores as such, summary included.
	replaced []Record
	// missing names parts of the retained context that cannot be read.
	missing []string
	// tailFirst puts the retained records before the summary.
	tailFirst bool
	// anchor is the record that Claude Code puts the retained ones after.
	anchor string
}

// summarize records a compaction whose record is the next one or already added.
func (t *transcript) summarize(r Record, summary string) *compaction {
	one := compaction{at: len(t.records), kept: len(t.records), Compaction: Compaction{ID: r.ID, Turn: r.Turn, Time: r.Time, State: ReadableSummary, Summary: summary}}
	if strings.TrimSpace(summary) == "" {
		one.State = UnreadableSummary
	}
	t.compactions = append(t.compactions, one)
	return &t.compactions[len(t.compactions)-1]
}

// keepFrom notes that a compaction kept the messages from one on, and returns
// the index of that one.
func (t *transcript) keepFrom(one *compaction, id string) int {
	after, found := t.after(id)
	if !found {
		if id != "" {
			one.missing = append(one.missing, "first retained record "+id+" is missing")
		}
		return one.kept
	}
	for _, r := range t.records[after-1:] {
		if r.Kind == MessageRecord && r.Role != SystemRole {
			one.Retained = append(one.Retained, r.ID)
		}
	}
	return after - 1
}

// ranCommand is how a model gets a command that the user ran in the harness.
func ranCommand(command, output string) []Part {
	return []Part{{Kind: TextPart, Text: "Ran `" + command + "`\n```\n" + output + "\n```"}}
}

func (t *transcript) limit(format string, args ...any) {
	if text := fmt.Sprintf(format, args...); !slices.Contains(t.limits, text) {
		t.limits = append(t.limits, text)
	}
}

// unread reports a limit that also hides whether an input is stored.
func (t *transcript) unread(format string, args ...any) {
	t.limit(format, args...)
	t.gap = cmp.Or(t.gap, fmt.Sprintf(format, args...))
}

// damaged reports what readLines and its caller could not read of a file.
func (t *transcript) damaged(path string, bad int, torn bool) {
	if bad > 0 {
		t.unread("%d records of %s could not be read", bad, filepath.Base(path))
	}
	if torn {
		t.unread("the last record of %s is incomplete", filepath.Base(path))
	}
}

// place names the next record by its place and content. After a rollback,
// another record can take the same place.
func (t *transcript) place(raw json.RawMessage) string {
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("#%d-%x", len(t.records), sum[:4])
}

// add appends a record. One without an ID, or whose ID the harness stored
// twice, is named after its place, so that an ID means one record.
func (t *transcript) add(r Record) {
	r.index = len(t.records)
	if r.ID == "" || t.taken[r.ID] {
		r.native = cmp.Or(r.native, r.ID)
		r.ID += t.place(r.Raw)
	}
	if t.taken == nil {
		t.taken = map[string]bool{}
	}
	t.taken[r.ID] = true
	t.records = append(t.records, r)
}

// ancestry returns the places of the records from the root to a leaf.
func (t *transcript) ancestry(leaf int, places map[string][]int, parent func(place int) string) (branch []int) {
	for leaf >= 0 {
		branch = append(branch, leaf)
		id := parent(leaf)
		if id == "" {
			break
		}
		// An ID can be stored again, so the parent is the nearest one before.
		before := slices.DeleteFunc(slices.Clone(places[id]), func(place int) bool { return place >= leaf })
		if len(before) == 0 {
			t.unread("record %s is missing, so nothing before it is known", id)
			break
		}
		leaf = slices.Max(before)
	}
	slices.Reverse(branch)
	return branch
}

// open returns the ID of the running turn, or "".
func (t *transcript) open() string {
	if n := len(t.turns); n > 0 && t.turns[n-1].State == InProgress {
		return t.turns[n-1].ID
	}
	return ""
}

// begin starts a turn. One that was still open got no outcome.
func (t *transcript) begin(id string) {
	if t.open() != "" {
		t.settle(Interrupted)
	}
	if slices.ContainsFunc(t.turns, func(one Turn) bool { return one.ID == id }) {
		id = fmt.Sprintf("%s#%d", id, len(t.turns))
	}
	t.turns = append(t.turns, Turn{id, InProgress})
}

// answer continues the latest turn with an assistant message. Without an open
// turn, an input that starts one only when the model reacts to it did so.
func (t *transcript) answer() {
	if n := len(t.records); t.loose > 0 && t.loose <= n {
		t.begin(t.records[t.loose-1].ID)
		for i := t.loose - 1; i < n; i++ {
			t.records[i].Turn = t.last()
		}
	}
	t.loose = 0
}

// offer adds an input that the model may not react to.
func (t *transcript) offer(r Record) {
	r.Turn = t.open()
	t.add(r)
	if r.Turn == "" && t.loose == 0 {
		t.loose = len(t.records)
	}
}

// last returns the ID of the latest turn.
func (t *transcript) last() string {
	if len(t.turns) == 0 {
		return ""
	}
	return t.turns[len(t.turns)-1].ID
}

func (t *transcript) settle(state TurnState) {
	if len(t.turns) > 0 {
		t.turns[len(t.turns)-1].State = state
	}
}

// after returns the index of the first record after another one, or false when
// that is not on the active branch.
func (t *transcript) after(id string) (int, bool) {
	i := slices.IndexFunc(t.records, func(r Record) bool { return r.ID == id })
	return i + 1, i >= 0
}

// hide keeps the last record from the model.
func (t *transcript) hide() {
	if t.hidden == nil {
		t.hidden = map[string]bool{}
	}
	t.hidden[t.records[len(t.records)-1].ID] = true
}

func (t *transcript) state(turn string) TurnState {
	for _, one := range t.turns {
		if one.ID == turn {
			return one.State
		}
	}
	return Completed // it lies between turns
}

// Read returns the selected part of a saved session without changing it.
func Read(ctx context.Context, s Selection) (Conversation, error) {
	t, err := s.read(ctx)
	if err != nil {
		return Conversation{}, err
	}
	return t.conversation(s), nil
}

func (s Selection) read(ctx context.Context) (*transcript, error) {
	a, err := s.Store.archive()
	if err != nil {
		return nil, err
	}
	if err := singleSegment(s.ID); err != nil {
		return nil, err
	}
	if s.Retry != nil && s.Retry.ID == "" && s.Retry.Before == nil {
		return nil, errors.New("an input to retry needs the ID it was sent with or the reference from before it")
	}
	if a.read == nil {
		capabilities, _ := s.Store.Surface.Capabilities("")
		return nil, fmt.Errorf("sessions of %s cannot be read: %s", s.Store.Surface, capabilities.Find("conversation_history", "records").Note)
	}
	t, err := a.read(ctx, s.Store.Dir, s.ID, s.Path)
	if err != nil {
		return nil, err
	}
	t.Harness = s.Store.Surface.Harness()
	t.Title = oneLine(t.Title)
	return t, nil
}

// Mark returns where a session stands, for a caller about to send an input
// whose ID its harness will not keep. The session has to be idle and must not
// get another input in between. A session that has stored nothing yet is not
// found; its reference is Reference{New: true}.
func (s Store) Mark(ctx context.Context, id string) (Reference, error) {
	t, err := Selection{Store: s, ID: id}.read(ctx)
	if err != nil {
		return Reference{}, err
	}
	if t.position != "" {
		return Reference{Position: t.position}, nil
	}
	if len(t.records) == 0 {
		return Reference{New: true}, nil
	}
	return Reference{Position: t.records[len(t.records)-1].ID}, nil
}

func (t *transcript) conversation(s Selection) Conversation {
	c := Conversation{Saved: t.Saved, Turns: append([]Turn{}, t.turns...), Records: []Record{}, Compactions: []Compaction{}, Limits: []string{}}
	for _, r := range t.records {
		if s.Unfinished || t.state(r.Turn) == Completed {
			c.Records = append(c.Records, r)
		}
	}
	from, used := t.base(s.Unfinished)
	for _, one := range t.compactions {
		if s.Unfinished || t.state(one.Turn) == Completed || used && one.ID == from.ID {
			c.Compactions = append(c.Compactions, one.Compaction)
		}
	}
	c.Context = t.context(s.Unfinished, from, used)
	if s.Retry != nil {
		c.Retry = t.retry(*s.Retry)
		if c.Retry.Outcome == Excluded {
			t.exclude(&c, from, used)
		}
	}
	c.Limits = append(c.Limits, t.limits...)
	return c
}

// base returns the compaction that the context of the selected turns starts
// from: the last one whose summary tells of nothing else.
func (t *transcript) base(unfinished bool) (compaction, bool) {
	other := func(r Record) bool { return r.Kind == MessageRecord && t.state(r.Turn) != Completed }
	for _, one := range slices.Backward(t.compactions) {
		if unfinished || !slices.ContainsFunc(t.records[:one.kept], other) {
			return one, true
		}
		t.limit("compaction %s is left out, because its summary also covers turns that did not complete; the records from before it stand instead", one.ID)
	}
	return compaction{}, false
}

// context puts together what the model would get.
func (t *transcript) context(unfinished bool, from compaction, used bool) Context {
	c := Context{Records: []Record{}, Summary: NoSummary, Missing: slices.Clone(t.contextMissing)}
	records := t.records
	if used {
		c.Summary, c.Compaction = from.State, from.ID
		c.Missing = append(c.Missing, from.missing...)
		records = slices.Concat(t.left(from, &c), t.records[from.at:])
		if from.State != ReadableSummary {
			t.limit("the summary of compaction %s cannot be read, so the context lacks everything it stood for", from.ID)
		}
	}
	for _, r := range records {
		summary := r.Kind == SummaryRecord && r.index < 0 && c.Summary == ReadableSummary
		if r.Kind != MessageRecord && !summary || t.hidden[r.ID] || !unfinished && t.state(r.Turn) != Completed {
			continue
		}
		if parts, edited := t.edited[r.ID]; edited {
			r.Parts = parts
		}
		r.Raw = nil
		c.Records = append(c.Records, r)
	}
	for _, missing := range c.Missing {
		t.limit("%s", missing)
	}
	return c
}

// left returns what a compaction put in the place of the records before it.
func (t *transcript) left(by compaction, c *Context) []Record {
	if by.replaced != nil {
		return by.replaced
	}
	summary := []Record{{ID: by.ID, Kind: SummaryRecord, Role: UserRole, Synthetic: true, Time: by.Time, index: -1, Parts: []Part{{Kind: TextPart, Text: by.Summary}}}}
	var retained []Record
	for _, id := range by.Retained {
		if after, found := t.after(id); found {
			retained = append(retained, t.records[after-1])
		} else {
			c.Missing = append(c.Missing, fmt.Sprintf("record %s, which compaction %s kept, is missing", id, by.ID))
		}
	}
	if by.tailFirst {
		return append(retained, summary...)
	}
	return append(summary, retained...)
}

// inputs returns the inputs from a record on.
func (t *transcript) inputs(from int) (found []Record) {
	for _, r := range t.records[from:] {
		if r.Kind == MessageRecord && r.Role == UserRole {
			found = append(found, r)
		}
	}
	return found
}

// says reports whether an input has the text that was sent.
func (r Record) says(text string) bool {
	return strings.TrimSpace(text) != "" && strings.TrimSpace(r.text()) == strings.TrimSpace(text)
}

// absent is the outcome for an input that was not found.
func (t *transcript) absent(reason string) *Retry {
	if t.gap != "" {
		return &Retry{Indeterminate, "", "the input can be in what could not be read: " + t.gap}
	}
	return &Retry{NotStored, "", reason}
}

// retry looks for the one input among those of the active branch.
func (t *transcript) retry(input Input) *Retry {
	found := slices.DeleteFunc(t.inputs(0), func(r Record) bool { return input.ID == "" || r.ID != input.ID && r.native != input.ID })
	switch {
	case len(found) > 1:
		return &Retry{Indeterminate, "", "several inputs have this ID"}
	case len(found) == 1 && strings.TrimSpace(input.Text) != "" && !found[0].says(input.Text):
		return &Retry{Indeterminate, "", "the input with this ID has another text"}
	case len(found) == 1:
		return &Retry{Excluded, found[0].ID, ""}
	case input.Before != nil:
		return t.retrySince(*input.Before, input.Text)
	case slices.ContainsFunc(t.queued, func(q string) bool {
		return strings.TrimSpace(q) != "" && strings.TrimSpace(q) == strings.TrimSpace(input.Text)
	}):
		return &Retry{Indeterminate, "", "an input with this text waits in the queue of the session, without an ID"}
	}
	return t.absent("no input on the active branch has this ID")
}

func (t *transcript) retrySince(before Reference, text string) *Retry {
	from, reason := 0, ""
	if !before.New {
		since := t.since
		if since == nil {
			since = t.following
		}
		if from, reason = since(before.Position); reason != "" {
			return &Retry{Indeterminate, "", reason}
		}
	}
	later := t.inputs(from)
	matching := slices.DeleteFunc(slices.Clone(later), func(r Record) bool { return !r.says(text) })
	switch {
	case len(later) == 0:
		return t.absent("no input was stored after the reference")
	case strings.TrimSpace(text) == "":
		return &Retry{Indeterminate, "", "inputs were stored after the reference, and there is no text to tell them apart"}
	case len(matching) == 0:
		return &Retry{Indeterminate, "", "only inputs with another text were stored after the reference"}
	case len(matching) > 1:
		return &Retry{Indeterminate, "", "several inputs with this text were stored after the reference"}
	}
	return &Retry{Excluded, matching[0].ID, ""}
}

func (t *transcript) following(position string) (int, string) {
	from, found := t.after(position)
	if !found {
		return 0, "the reference is not on the active branch"
	}
	return from, ""
}

// exclude takes the input to retry out of the context.
func (t *transcript) exclude(c *Conversation, from compaction, used bool) {
	is := func(r Record) bool { return r.ID == c.Retry.Record && r.Kind == MessageRecord }
	if at, _ := t.after(c.Retry.Record); used && at <= from.at && !slices.ContainsFunc(c.Context.Records, is) {
		c.Retry.Outcome = Indeterminate
		c.Retry.Reason = "a compaction replaced the input, so the context can still tell of it"
		return
	}
	if i := slices.IndexFunc(c.Context.Records, is); i >= 0 {
		c.Context.Records = slices.Delete(c.Context.Records, i, i+1)
	}
}

// text joins the text parts.
func (r Record) text() string {
	var texts []string
	for _, p := range r.Parts {
		if p.Kind == TextPart {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// firstPrompt returns what stands in for a missing title: the first input of the
// user, or else of another sender.
func (t *transcript) firstPrompt() (text string) {
	for _, r := range t.records {
		if r.Kind == MessageRecord && r.Role == UserRole && strings.TrimSpace(r.text()) != "" {
			if !r.Synthetic {
				return r.text()
			}
			text = cmp.Or(text, r.text())
		}
	}
	return text
}
