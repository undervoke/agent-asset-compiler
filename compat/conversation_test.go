//go:build compat

package compat

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
)

func (r *rig) store(surface session.Surface) session.Store {
	r.t.Helper()
	store, err := r.host().Store(surface)
	if err != nil {
		r.t.Fatal(err)
	}
	return store
}

func (r *rig) read(selection session.Selection) session.Conversation {
	r.t.Helper()
	c, err := session.Read(context.Background(), selection)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

// saved waits until the only session of a store has ended its last turn.
func (r *rig) saved(store session.Store) session.Conversation {
	r.t.Helper()
	var c session.Conversation
	r.wait("the stored turn to complete", func() bool {
		list, err := store.List(context.Background(), 0)
		if err != nil || len(list) > 1 {
			r.t.Fatalf("saved sessions: %+v %v", list, err)
		}
		if len(list) == 0 {
			return false
		}
		if list[0].CWD != r.work || list[0].Title == "" {
			r.t.Fatalf("saved session: %+v", list[0])
		}
		c = r.read(session.Selection{Store: store, ID: list[0].ID, Unfinished: true})
		return len(c.Turns) > 0 && c.Turns[len(c.Turns)-1].State == session.Completed
	})
	return c
}

func texts(records []session.Record) string {
	var all strings.Builder
	for _, r := range records {
		for _, p := range r.Parts {
			all.WriteString(string(p.Kind) + " " + string(p.Input) + " " + p.Text + "\n")
		}
	}
	return all.String()
}

// stores checks that the store has the session, with an input that reached the
// model. A harness that stores its messages in another form otherwise reads as a
// session without them. Delete with the harness from session.Read.
func (r *rig) stores(connected session.Connection, input string) {
	r.t.Helper()
	c := r.saved(r.store(connected.Surface))
	if c.Identity != connected.Identity || !strings.Contains(texts(c.Context.Records), input) {
		r.t.Fatalf("stored: %+v", c)
	}
}

// keeps compares the context that is read after a compaction with the request
// that the harness made from it. A harness that marks a compaction in another
// way otherwise passes for one that never compacted, and a fork gets what the
// model no longer had.
func (r *rig) keeps(surface session.Surface, request int) {
	r.t.Helper()
	sent := r.m.call(request)
	c := r.saved(r.store(surface))
	if c.Context.Summary != session.ReadableSummary || len(c.Compactions) != 1 || !strings.Contains(texts(c.Context.Records), summarized) {
		r.t.Errorf("compactions: %+v", c.Compactions)
	}
	if !strings.Contains(texts(c.Records), "echo hi") {
		r.t.Error("the records lack what was compacted")
	}
	// The answer to the request came after it.
	for _, one := range c.Context.Records[:len(c.Context.Records)-1] {
		for _, p := range one.Parts {
			quoted, _ := json.Marshal(strings.TrimSpace(p.Text))
			if text := string(quoted[1 : len(quoted)-1]); one.Role != session.SystemRole && one.Kind != session.SummaryRecord && !strings.Contains(sent, text) {
				r.t.Errorf("the model did not get %+v", p)
			}
		}
	}
	if calls := strings.Count(texts(c.Context.Records), "echo hi"); (calls > 0) != strings.Contains(sent, "echo hi") {
		r.t.Errorf("the context has %d calls:\n%s\nsent:\n%.3000s", calls, texts(c.Context.Records), sent)
	}
}
