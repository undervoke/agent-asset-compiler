package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// Destination is where a new worker session goes.
type Destination struct {
	Store Store `json:"store"`
	// CWD is the directory that the worker will run in.
	CWD string `json:"cwd"`
}

// Transferred tells what became of a transfer.
type Transferred struct {
	Outcome TransferOutcome `json:"outcome"`
	// Reason tells why no session, or only part of one, was created.
	Reason string `json:"reason,omitempty"`
	// Session is the new one. Pi resumes it by its path, the others by its ID.
	Session *Saved `json:"session,omitempty"`
	// Retry tells what became of the input of the selection.
	Retry *Retry `json:"retry,omitempty"`
	// Changes are what the new session lacks or holds in another form.
	Changes []string `json:"changes"`
	// Unverified are what APK cannot guarantee of the source or the new session.
	Unverified []string `json:"unverified"`
}

type TransferOutcome string

const (
	Created TransferOutcome = "created"
	// PartlyCreated means that writing failed and left something in the store,
	// but no session that opens.
	PartlyCreated TransferOutcome = "partly_created"
	// Refused means that the selected context cannot be passed on as asked. The
	// store is unchanged.
	Refused TransferOutcome = "refused"
	// Unsupported means that APK creates no sessions for the surface.
	Unsupported TransferOutcome = "unsupported"
)

// draft is a context in the form that all writers take: it starts with an
// input, has only text, calls and results, and each call is followed by one
// result.
type draft struct {
	cwd, title string
	records    []Record
	changes
	unverified []string // of what the writer did
}

// changes counts by kind what the new session does not hold as it was.
type changes struct {
	kinds  []string // in order
	counts map[string]int
}

func (c *changes) changed(kind string) {
	if c.counts == nil {
		c.counts = map[string]int{}
	}
	if c.counts[kind]++; c.counts[kind] == 1 {
		c.kinds = append(c.kinds, kind)
	}
}

func (c *changes) list() []string {
	list := []string{}
	for _, kind := range c.kinds {
		list = append(list, fmt.Sprintf("%s: %d", kind, c.counts[kind]))
	}
	return list
}

// transferred stands where a harness names the model of a message.
const transferred = "transferred"

const milliseconds = "2006-01-02T15:04:05.000Z"

// Transfer writes the selected context to a new session that a worker can
// resume. It calls no model and changes neither the source nor another session.
// The new session holds earlier tool calls as records with their results, which
// the harness does not run again.
func Transfer(ctx context.Context, from Selection, to Destination) (Transferred, error) {
	result := Transferred{Changes: []string{}, Unverified: []string{}}
	a, err := to.Store.archive()
	if err != nil {
		return result, err
	}
	if !filepath.IsAbs(to.CWD) {
		return result, fmt.Errorf("working directory %q is not absolute", to.CWD)
	}
	capabilities, err := to.Store.Surface.Capabilities("")
	if err != nil {
		return result, err
	}
	if !capabilities.Supports("conversation_transfer", "target") {
		result.Outcome, result.Reason = Unsupported, capabilities.Find("conversation_transfer", "target").Note
		return result, nil
	}
	c, err := Read(ctx, from)
	if err != nil {
		return result, err
	}
	result.Retry, result.Unverified = c.Retry, append(result.Unverified, c.Limits...)
	d := &draft{title: c.Title}
	// The harness compares it with its own working directory, which has no links.
	if d.cwd, err = filepath.EvalSymlinks(to.CWD); err != nil {
		return result, err
	}
	d.records, d.changes = drafted(c)
	if result.Reason = refusal(c, d); result.Reason != "" {
		result.Outcome = Refused
		return result, nil
	}
	saved, err := a.write(ctx, to.Store.Dir, d)
	result.Outcome, result.Changes, result.Unverified = Created, d.changes.list(), append(result.Unverified, d.unverified...)
	if err != nil {
		if !errors.As(err, new(errPartial)) {
			return Transferred{Changes: []string{}, Unverified: []string{}}, err
		}
		result.Outcome, result.Reason = PartlyCreated, err.Error()
	}
	saved.Harness, saved.Title, saved.CWD, saved.UpdatedAt = to.Store.Surface.Harness(), d.title, d.cwd, time.Now().UTC()
	result.Session = &saved
	return result, nil
}

// refusal tells why a context cannot be passed on as asked, or nothing.
func refusal(c Conversation, d *draft) string {
	switch {
	case c.Context.Summary == UnreadableSummary:
		return "the summary that the context starts from cannot be read"
	case c.Retry != nil && c.Retry.Outcome == Indeterminate:
		return "whether the context holds the input to retry is not known: " + c.Retry.Reason
	case len(d.records) == 0:
		return "the selected context is empty"
	}
	return ""
}

// drafting brings a context into the form of a draft.
type drafting struct {
	changes
	list    []Record
	pending []Record // the results of the last answer, which follow all its calls
	turn    string   // of the last answer
	now     time.Time

	calls   map[string]int    // how often each ID is that of a call
	results map[string][]Part // by call, attachments included
	taken   map[string]bool   // the IDs of the calls in list

	states   map[string]TurnState
	answered map[string]bool // the turns with an answer
}

func newDrafting(c Conversation) *drafting {
	d := &drafting{now: time.Now().UTC(), calls: map[string]int{}, results: map[string][]Part{}, taken: map[string]bool{}, states: map[string]TurnState{"": Completed}, answered: map[string]bool{}}
	for _, one := range c.Turns {
		d.states[one.ID] = one.State
	}
	for _, r := range c.Context.Records {
		if r.Role == AssistantRole && r.Turn != "" {
			d.answered[r.Turn] = true
		}
		for _, p := range r.Parts {
			if p.Kind == ToolCallPart {
				d.calls[p.CallID]++
			} else if p.CallID != "" {
				d.results[p.CallID] = append(d.results[p.CallID], p)
			}
		}
	}
	return d
}

// drafted returns the context as a draft holds it, and what that changed.
func drafted(c Conversation) ([]Record, changes) {
	d := newDrafting(c)
	for _, r := range c.Context.Records {
		if r.Role == SystemRole {
			d.changed("messages about the source harness and its environment, left out")
			continue
		}
		if r.Time.IsZero() {
			r.Time = d.now
		}
		parts, answers := r.Parts, []Record(nil)
		r.Parts = nil
		for _, p := range parts {
			if p.Kind == ToolCallPart {
				var result Part
				p, result = d.call(p)
				answers = append(answers, Record{Role: ToolRole, Time: r.Time, Parts: []Part{result}})
			} else if p = d.text(r, p); p.Text == "" {
				continue
			}
			r.Parts = append(r.Parts, p)
		}
		if len(r.Parts) == 0 {
			continue
		}
		d.add(r)
		d.pending = append(d.pending, answers...)
	}
	return append(d.list, d.pending...), d.changes
}

// text returns what stands for a part other than a call. It is empty for one
// that is left out, or that goes with its call.
func (d *drafting) text(r Record, p Part) Part {
	text := Part{Kind: TextPart}
	answered := p.CallID != "" && d.calls[p.CallID] == 1
	switch p.Kind {
	case TextPart:
		text.Text = p.Text
		if r.Kind == SummaryRecord {
			d.changed("summaries of earlier messages, turned into an input")
			text.Text = "This conversation continues an earlier one. The summary of what it no longer holds:\n\n" + p.Text
		}
	case ReasoningPart:
		d.changed("pieces of reasoning, left out")
	case AttachmentPart:
		d.changed("attachments, replaced with their name")
		if !answered {
			text.Text = attached(p)
		}
	case ToolResultPart:
		if !answered {
			d.changed("results whose call is not part of the context, turned into text")
			text.Text = "[Result of an earlier call]\n" + p.Text
			if p.Failed {
				text.Text = "[Result of an earlier call, which failed]\n" + p.Text
			}
		}
	}
	if strings.TrimSpace(text.Text) == "" {
		text.Text = ""
	}
	return text
}

// noResult stands for the result of a call that has none.
const noResult = "[No result of this call was recorded.]"

// callID is what every provider takes as the ID of a call.
var callID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// call returns a call and its result, which every provider wants.
func (d *drafting) call(p Part) (call, result Part) {
	result = Part{Kind: ToolResultPart, Failed: true, Text: noResult}
	if found := d.results[p.CallID]; d.calls[p.CallID] == 1 && len(found) > 0 {
		result = found[0]
		for _, more := range found[1:] {
			result.Text = strings.TrimPrefix(result.Text+"\n"+attached(more), "\n")
		}
	} else {
		d.changed("calls without a recorded result, which a note replaces")
	}
	if !callID.MatchString(p.CallID) || d.taken[p.CallID] {
		p.CallID = "call_" + strings.ReplaceAll(host.UUID(), "-", "")
	}
	d.taken[p.CallID], result.CallID, result.Name = true, p.CallID, p.Name
	var object map[string]json.RawMessage
	if json.Unmarshal(p.Input, &object) != nil || object == nil {
		input := p.Input
		if !json.Valid(input) {
			input = encode(string(input))
		}
		p.Input = encode(map[string]any{"input": input})
	}
	return p, result
}

// add appends a message, so that each answer follows an input of its turn.
func (d *drafting) add(r Record) {
	last := &Record{Role: AssistantRole}
	if len(d.list) > 0 {
		last = &d.list[len(d.list)-1]
	}
	if r.Role != AssistantRole {
		r.Role = UserRole
		r.aside = r.Kind == SummaryRecord || d.states[r.Turn] == Completed && !d.answered[r.Turn]
		if last.Role == UserRole && !last.aside && !r.aside && last.Turn == r.Turn {
			d.changed("inputs of one turn, joined")
			last.Parts = append(last.Parts, r.Parts...)
			return
		}
		d.list, d.pending = append(append(d.list, d.pending...), r), nil
		return
	}
	// Calls made at once can be stored one by one.
	if len(d.list) > 0 && last.Role == AssistantRole && (len(d.pending) == 0 && r.Turn == d.turn || r.Parent != "" && r.Parent == last.ID) {
		last.Parts, last.ID = append(last.Parts, r.Parts...), r.ID
		return
	}
	if last.aside && last.Kind != SummaryRecord && last.Turn == r.Turn {
		last.aside = false
	}
	if (last.Role == AssistantRole || last.aside) && len(d.pending) == 0 {
		// Providers want an input before an answer.
		d.changed("inputs that are not part of the context, which a note replaces")
		d.list = append(d.list, Record{Role: UserRole, Time: r.Time, Parts: []Part{{Kind: TextPart, Text: "[An input that is left out here led to the following.]"}}})
	}
	d.list, d.pending, d.turn = append(append(d.list, d.pending...), r), nil, r.Turn
}

func attached(p Part) string { return "[Attachment that was not transferred: " + p.Name + "]" }
