//go:build compat

package compat

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
)

// Sending the launch model in set_model would bill the wrong model despite
// reporting that the requested model was selected. Delete when CompactNow no
// longer selects the model on Claude stream-JSON.
func TestClaudeCompactNow(t *testing.T) {
	r := claudeRig(t)
	model := make(chan string, 1)
	r.m.onSummary = func(_ context.Context, body []byte) {
		select {
		case model <- requestedModel(body):
		default:
		}
	}
	r.m.script = []reply{claudeTool("echo hi"), {Text: "A0"}}
	w := claudeStream(r, "--model", "fake")
	r.prompt(w)
	store := r.store(session.ClaudeStreamJSON)
	saved := r.saved(store)
	got, err := w.CompactNow(t.Context(), message.Compaction{Model: "fake2", Session: session.Selection{Store: store, ID: saved.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != message.CompactCompleted || !got.TransferReady || got.Compaction == nil || !strings.Contains(got.Compaction.Summary, summarized) {
		t.Fatalf("stored summary is not transferable: %+v", got)
	}
	select {
	case selected := <-model:
		if selected != "fake2" {
			t.Fatalf("summary request used %q instead of fake2", selected)
		}
	default:
		t.Fatal("no summary request reached the model")
	}
	if !strings.Contains(got.ModelSelected, "fake2") {
		r.t.Errorf("selection not reported: %+v", got)
	}
}

// Sending /compact as a prompt can bill a model call and append a turn after
// reopening a transferred session. Delete when ACP offers a dedicated compaction request.
func TestAntigravityCompactNow(t *testing.T) {
	r := agyRig(t)
	store := r.store(session.AntigravityACP)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	path := r.write("source.jsonl", `{"type":"session","version":3,"id":"source","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}
{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":"FIRST"}}
{"type":"message","id":"b","parentId":"a","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ANSWER-1"}]}}
{"type":"message","id":"c","parentId":"b","message":{"role":"user","content":"SECOND"}}
{"type":"message","id":"d","parentId":"c","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ANSWER-2"}]}}
`)
	from := session.Selection{Store: session.Store{Surface: session.PiRPC, Dir: r.home}, Path: path}
	made, err := session.Transfer(ctx, from, session.Destination{Store: store, CWD: r.work})
	if err != nil || made.Outcome != session.Created {
		t.Fatalf("transfer: %+v %v", made, err)
	}
	w := agyACP(r, made.Session.ID)
	selection := session.Selection{Store: store, ID: made.Session.ID, Unfinished: true}
	before := r.read(selection)
	got, compactErr := w.CompactNow(ctx, message.Compaction{Session: selection})
	after := r.read(selection)
	if r.m.count() != 0 || !reflect.DeepEqual(before.Records, after.Records) {
		t.Fatalf("compaction on a reopened session made %d ordinary requests; stored context:\n%s", r.m.count(), texts(after.Context.Records))
	}
	if compactErr == nil {
		t.Fatalf("unsupported compaction was accepted: %+v", got)
	}
}
