//go:build compat

package compat

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The real Cursor SDK talks only to a local backend that never completes a
// run. This exercises the adapter, not a model, so it gives no verified_version.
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
	Agent, Model, Run, Error string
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
