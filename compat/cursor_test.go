//go:build compat

package compat

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The real Cursor SDK talks only to a local backend. This exercises the SDK
// integration and local store without involving the Cursor service.
//
//go:embed cursor_worker.mjs
var cursorWorker string

func cursorOffline(t *testing.T) *rig {
	sdk := os.Getenv("APK_CURSOR_SDK")
	if sdk == "" {
		t.Skip("needs APK_CURSOR_SDK, the directory of an installed @cursor/sdk")
	}
	var manifest struct{ Version string }
	if err := readJSON(filepath.Join(sdk, "package.json"), &manifest); err != nil {
		t.Fatal(err)
	}
	t.Logf("version %s", manifest.Version)
	return newRig(t, nil, "CURSOR_API_KEY=offline")
}

const loopback = `(version 1) (allow default) (deny network-outbound) (allow network-outbound (remote ip "localhost:*"))`

type cursorResult struct {
	Compact                  message.Compacted
	Agent, Model, Run, Error string
	Shown                    string
	Sent                     []byte
	Receipt                  message.Receipt
}

func (r *rig) cursor(action string, options map[string]any) cursorResult {
	r.t.Helper()
	options["local"] = map[string]any{"cwd": r.work, "settingSources": []string{"user", "project"}}
	encoded, _ := json.Marshal(options)
	// The SDK may dispatch Stop after run.wait returns. Keep it alive until
	// the rig has observed the hook, just as for the other workers.
	r.stream(func([]byte) {}, "sandbox-exec", "-p", loopback, "node", r.write("worker.mjs", cursorWorker),
		os.Getenv("APK_CURSOR_SDK"), r.write("adapter.mjs", message.CursorInjector), action, string(encoded))
	var result cursorResult
	r.wait("the Cursor SDK result", func() bool {
		return readJSON(filepath.Join(r.home, "cursor.json"), &result) == nil
	})
	return result
}

// A renamed RPC method or misread model ID prevents agent creation.
// Delete with model.FromCursor.
func TestCursorOfflineCatalog(t *testing.T) {
	r := cursorOffline(t)
	r.pack()
	got := r.cursor("catalog", map[string]any{})
	if got.Model != "offline" || got.Agent == "" {
		t.Fatalf("agent: %+v", got)
	}
}

// A stale binding or run ID loses the link between the receipt and the
// agent's lifecycle. Delete with Cursor SDK local runs.
func TestCursorOfflineHook(t *testing.T) {
	r := cursorOffline(t)
	r.install(session.CursorSDK, "project", "answer", hook.SessionStart, hook.Stop)
	got := r.cursor("inject", map[string]any{})
	if got.Run == "" || got.Receipt.NativeID != got.Run || got.Receipt.Outcome != message.Accepted || got.Receipt.Wake.Outcome != message.WakeImplicit {
		t.Fatalf("run: %+v", got)
	}
	r.wait("the cancelled run to stop", func() bool { return len(r.events()[hook.Stop]) > 0 })
	seen := r.events()
	if len(seen[hook.SessionStart]) == 0 || seen[hook.SessionStart][0].ID != got.Agent || seen[hook.Stop][0].ID != got.Agent {
		t.Fatalf("agent %s: %+v", got.Agent, seen)
	}
}

// The SDK rejects stale built-in names at creation, before a run starts.
// Delete with Cursor SDK built-in exposure.
func TestCursorOfflineTool(t *testing.T) {
	r := cursorOffline(t)
	plan, err := tool.Expose(session.CursorSDK, tool.Exposure{Show: []tool.Target{{Builtin: "read"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	option := plan.Settings[0]
	if got := r.cursor("tools", map[string]any{option.Key[0]: option.Value}); got.Agent == "" {
		t.Fatalf("the SDK could not start the agent with the selected tool: %s", got.Error)
	}
}

// sends reports whether a request refers to a message for the model with a text,
// which it does by the hash of the message.
func sends(request, checkpoints []byte, text string) bool {
	for line := range bytes.Lines(checkpoints) {
		var blob struct {
			BlobID string
			Data   []byte `json:"dataBase64"`
		}
		json.Unmarshal(line, &blob)
		hash, _ := hex.DecodeString(blob.BlobID)
		if json.Valid(blob.Data) && bytes.Contains(blob.Data, []byte(text)) && bytes.Contains(request, hash) {
			return true
		}
	}
	return false
}

// The SDK can open an agent and leave out the messages that it cannot place,
// which only what it then shows and sends tells. Delete with cursor-sdk from
// session.Transfer.
func TestCursorOfflineTransfer(t *testing.T) {
	r := cursorOffline(t)
	selection := r.cursorConversation()
	store := selection.Store
	resumed := r.cursor("resume", map[string]any{"agent": selection.ID})
	if !bytes.Contains(resumed.Sent, []byte("NEXT-1")) {
		t.Fatalf("the agent did not resume: %+v", resumed)
	}
	checkpoints, _ := os.ReadFile(filepath.Join(store.Dir, "checkpoints.ndjson"))
	for _, text := range []string{"OPEN-0", "RESULT-41", "ANSWER-1"} {
		if !strings.Contains(resumed.Shown, text) || !sends(resumed.Sent, checkpoints, text) {
			t.Errorf("the SDK does not show or send %s: %s", text, resumed.Shown)
		}
	}
	list, err := store.List(context.Background(), 0)
	if err != nil || len(list) != 1 || list[0].ID != selection.ID || list[0].CWD != r.work {
		t.Errorf("saved agents: %+v %v", list, err)
	}
	c, err := session.Read(context.Background(), session.Selection{Store: store, ID: selection.ID})
	if got := texts(c.Context.Records); err != nil || !strings.Contains(got, "RESULT-41") || !strings.Contains(got, "ANSWER-1") {
		t.Errorf("read back: %+v %v", c, err)
	}
}

func (r *rig) cursorConversation() session.Selection {
	r.t.Helper()
	source := r.write("source.jsonl", `{"type":"session","version":3,"id":"source","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}
{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":"OPEN-0"}}
{"type":"message","id":"b","parentId":"a","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"call_0","name":"bash","arguments":{"command":"echo"}}]}}
{"type":"message","id":"c","parentId":"b","message":{"role":"toolResult","toolCallId":"call_0","toolName":"bash","content":[{"type":"text","text":"RESULT-41"}]}}
{"type":"message","id":"d","parentId":"c","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ANSWER-1"}]}}
`)
	from := session.Selection{Store: session.Store{Surface: session.PiRPC, Dir: r.home}, Path: source}
	store := session.Store{Surface: session.CursorSDK, Dir: filepath.Join(r.home, "store")}
	made, err := session.Transfer(context.Background(), from, session.Destination{Store: store, CWD: r.work})
	if err != nil || made.Outcome != session.Created {
		r.t.Fatalf("transfer: %+v %v", made, err)
	}
	return session.Selection{Store: store, ID: made.Session.ID}
}

// Reusing a summary ID hides a replacement; ignoring a missing prompt blob
// offers an incomplete conversation for transfer. Delete with compactCursor.
func TestCursorOfflineCompactNow(t *testing.T) {
	r := cursorOffline(t)
	r.pack()
	selection := r.cursorConversation()
	got := r.cursor("compact", map[string]any{"agent": selection.ID})
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	c := got.Compact
	if c.Outcome != message.CompactCompleted || c.TransferReady || !c.Changed || c.Compaction == nil || !strings.Contains(c.Compaction.Summary, "SECOND-SUMMARY") {
		t.Fatalf("second compaction has a readable summary but lost part of its prompt: %+v", c)
	}
	if !strings.Contains(strings.Join(c.Limits, "\n"), strings.Repeat("11", 32)) {
		t.Fatalf("missing prompt reference not reported: %+v", c.Limits)
	}
}
