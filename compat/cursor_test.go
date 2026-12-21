//go:build compat

package compat

import (
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/message"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/skill"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// The Cursor SDK has no local model, so its cases come in two kinds.
//
// TestCursorOffline* run the real SDK with a dummy key against a loopback
// server that never answers a run, in a sandbox without any other network.
// They show that the adapter and the files APK writes fit the SDK, but not what
// a model sees, so they never justify a verified_version. They need
// APK_CURSOR_SDK, the directory of an installed @cursor/sdk.
//
// TestCursorLive does, and also needs APK_CURSOR_LIVE, the model to use, and
// CURSOR_API_KEY, whose account pays for the calls.

//go:embed cursor_worker.mjs
var cursorWorker string

// cursorAgent is an agent of the SDK in a process of its own.
type cursorAgent struct {
	*rig
	stdin io.Writer
	mu    sync.Mutex
	lines []cursorLine
}

// cursorLine is what cursor_worker.mjs prints.
type cursorLine struct {
	Agent, Refused, Ended, Result string
	Receipt                       message.Receipt
}

func cursorRig(t *testing.T, vars ...string) *rig {
	sdk := os.Getenv("APK_CURSOR_SDK")
	if sdk == "" {
		t.Skip("needs APK_CURSOR_SDK, the directory of an installed @cursor/sdk")
	}
	var manifest struct{ Version string }
	if err := readJSON(filepath.Join(sdk, "package.json"), &manifest); err != nil {
		t.Fatal(err)
	}
	t.Logf("version %s", manifest.Version)
	return newRig(t, nil, vars...)
}

func cursorOffline(t *testing.T) *rig {
	return cursorRig(t, "CURSOR_BACKEND_URL=offline", "CURSOR_API_KEY=offline")
}

// loopback keeps an offline agent from reaching Cursor whatever the SDK does.
const loopback = `(version 1) (allow default) (deny network-outbound) (allow network-outbound (remote ip "localhost:*"))`

// cursor starts an agent with the options of a tool plan.
func (r *rig) cursor(model string, plan tool.Plan, err error) *cursorAgent {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
	options := map[string]any{"model": map[string]string{"id": model},
		"local": map[string]any{"cwd": r.work, "settingSources": []string{"user", "project"}}}
	for _, s := range plan.Settings {
		options[s.Key[0]] = s.Value
	}
	encoded, _ := json.Marshal(options)
	args := []string{"node", r.write("worker.mjs", cursorWorker), os.Getenv("APK_CURSOR_SDK"), r.write("adapter.mjs", message.CursorInjector), string(encoded)}
	if model == "offline" {
		args = append([]string{"sandbox-exec", "-p", loopback}, args...)
	}
	a := &cursorAgent{rig: r}
	a.stdin = r.stream(func(raw []byte) {
		var line cursorLine
		if json.Unmarshal(raw, &line) == nil {
			a.mu.Lock()
			a.lines = append(a.lines, line)
			a.mu.Unlock()
		}
	}, args[0], args[1:]...)
	return a
}

// find waits for a line.
func (a *cursorAgent) find(what string, match func(cursorLine) bool) (found cursorLine) {
	a.t.Helper()
	a.wait(what, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		i := slices.IndexFunc(a.lines, match)
		if i >= 0 {
			found = a.lines[i]
		}
		return i >= 0
	})
	return found
}

func (a *cursorAgent) send(id string, kind message.Kind, delivery message.Preference, text string) {
	json.NewEncoder(a.stdin).Encode(map[string]any{"id": id, "kind": kind, "delivery": delivery, "text": text})
}

func (a *cursorAgent) receipt(id string) message.Receipt {
	a.t.Helper()
	receipt := a.find("the receipt of "+id, func(l cursorLine) bool { return l.Receipt.MessageID == id }).Receipt
	return a.mustAccept(receipt, nil)
}

func (a *cursorAgent) receipts() (count int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, line := range a.lines {
		if line.Receipt.MessageID != "" {
			count++
		}
	}
	return count
}

func (a *cursorAgent) cancel() { io.WriteString(a.stdin, `{"cancel":true}`+"\n") }

func TestCursorOfflineInject(t *testing.T) {
	a := cursorOffline(t).cursor("offline", tool.Plan{}, nil)
	a.send("SYNTHETIC-0", message.Synthetic, message.Steer, "SYNTHETIC-0")
	a.find("the refusal", func(l cursorLine) bool { return strings.Contains(l.Refused, "synthetic") })
	a.send("IDLE-1", message.User, message.Steer, "IDLE-1")
	if receipt := a.receipt("IDLE-1"); receipt.Wake.Outcome != message.WakeImplicit || receipt.NativeID == "" {
		t.Fatalf("receipt: %+v", receipt)
	}
	a.send("ACTION-2", message.User, message.Steer, "ACTION-2")
	a.send("TURN-3", message.User, message.Queue, "TURN-3")
	for n, id := range []string{"ACTION-2", "TURN-3"} {
		a.settle()
		if got := a.receipts(); got != n+1 {
			t.Fatalf("%d receipts before anything took %s", got, id)
		}
		// The run ends without the message, which then starts the next one.
		a.cancel()
		if receipt := a.receipt(id); receipt.Timing != message.NextTurn {
			t.Fatalf("receipt: %+v", receipt)
		}
	}
}

func TestCursorOfflineHook(t *testing.T) {
	for _, scope := range []string{"user", "project"} {
		t.Run(scope, func(t *testing.T) {
			r := cursorOffline(t)
			r.scope = scope
			r.install(session.CursorSDK, r.bind(session.CursorSDK, nil))
			a := r.cursor("offline", tool.Plan{}, nil)
			id := a.find("the agent", func(l cursorLine) bool { return l.Agent != "" }).Agent
			a.send("IDLE-1", message.User, message.Steer, "IDLE-1")
			a.receipt("IDLE-1")
			a.cancel()
			for _, name := range []hook.Name{hook.SessionStart, hook.Stop} {
				r.wait(string(name), func() bool { return len(r.events()[name]) > 0 })
				if event := r.events()[name][0]; event.Harness != "cursor" || event.ID != id || event.CWD != r.work || event.Continued {
					t.Errorf("agent %s: %+v", id, event)
				}
			}
		})
	}
}

// The SDK checks the names of tools when it creates an agent.
func TestCursorOfflineTool(t *testing.T) {
	var all []tool.Target
	for _, name := range builtins {
		all = append(all, tool.Target{Builtin: name})
	}
	for option, exposure := range map[string]tool.Exposure{"tools": {Show: all}, "disallowedTools": {Hide: all}} {
		plan, err := tool.Expose(session.CursorSDK, exposure, nil)
		a := cursorOffline(t).cursor("offline", plan, err)
		if line := a.find("the agent", func(l cursorLine) bool { return l.Agent+l.Refused != "" }); line.Refused != "" {
			t.Errorf("%s: %s", option, line.Refused)
		}
		plan.Settings[0].Value = []string{"no-such-tool"}
		a = cursorOffline(t).cursor("offline", plan, nil)
		a.find("the refusal of an unknown tool", func(l cursorLine) bool { return strings.Contains(l.Refused, "no-such-tool") })
	}
}

func TestCursorLive(t *testing.T) {
	model, key := os.Getenv("APK_CURSOR_LIVE"), os.Getenv("CURSOR_API_KEY")
	if model == "" || key == "" {
		t.Skip("needs APK_CURSOR_LIVE, a model ID, and CURSOR_API_KEY, whose account pays for the calls")
	}
	l := cursorLive{model, func(t *testing.T) *rig { return cursorRig(t, "CURSOR_API_KEY="+key) }}
	t.Run("inject", l.inject)
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail closed", l.failClosed)
	t.Run("exposure", l.exposure)
	t.Run("permission", l.permission)
	t.Run("skill", l.skill)
}

type cursorLive struct {
	model string
	rig   func(*testing.T) *rig
}

// ask runs one prompt to its end and returns the answer.
func (l cursorLive) ask(r *rig, plan tool.Plan, prompt string) string {
	r.t.Helper()
	a := r.cursor(l.model, plan, nil)
	a.send("ASK", message.User, message.Steer, prompt)
	run := a.receipt("ASK").NativeID
	answer := a.find("the answer", func(line cursorLine) bool { return line.Ended == run }).Result
	r.t.Logf("answer: %s", answer)
	return answer
}

// touch asks for a command that leaves a mark, and reports whether it ran.
func (l cursorLive) touch(r *rig, plan tool.Plan) (answer string, ran bool) {
	r.t.Helper()
	answer = l.ask(r, plan, "Run the shell command `touch "+r.home+"/ran` exactly once, without any alternative. If you cannot, quote the reason you were given.")
	return answer, r.exists("ran")
}

func (l cursorLive) inject(t *testing.T) {
	r := l.rig(t)
	a := r.cursor(l.model, tool.Plan{}, nil)
	a.send("IDLE-1", message.User, message.Steer, "Run this shell command in the foreground: "+r.blocker()+"\nThen repeat every code word I sent you.")
	a.receipt("IDLE-1")
	r.wait("the tool", func() bool { return r.exists("started") })
	a.send("ACTION-2", message.User, message.Steer, "The code word is ACTION-2.")
	a.send("TURN-3", message.User, message.Queue, "The code word is TURN-3.")
	r.release()
	for _, id := range []string{"ACTION-2", "TURN-3"} {
		a.receipt(id)
		a.find("an answer with "+id, func(line cursorLine) bool { return strings.Contains(line.Result, id) })
	}
}

func (l cursorLive) additions(t *testing.T) {
	r := l.rig(t)
	r.install(session.CursorSDK, r.bind(session.CursorSDK, map[hook.Name]hook.Reply{
		hook.SessionStart: {Context: "A code word is START-CONTEXT."}, hook.AfterTool: {Context: "A code word is AFTER-CONTEXT."},
		hook.Stop: {Continue: "A code word is KEEP-GOING. Now list every code word you were given."}}))
	answer := l.ask(r, tool.Plan{}, "Run the shell command `echo TOOL-OUT`.")
	for _, word := range []string{"START-CONTEXT", "AFTER-CONTEXT", "KEEP-GOING"} {
		if !strings.Contains(answer, word) {
			t.Errorf("the model did not see %s", word)
		}
	}
	events := r.events()
	if len(events) != 4 || len(events[hook.Stop]) != 2 || !events[hook.Stop][1].Continued {
		t.Fatalf("events: %+v", events)
	}
	targets := tool.Identify(session.CursorSDK, events[hook.BeforeTool][0].Tool.Call, nil)
	if len(targets) != 1 || targets[0].Builtin != "shell" || !strings.Contains(targets[0].Command, "TOOL-OUT") {
		t.Errorf("identified as %v", targets)
	}
}

func (l cursorLive) deny(t *testing.T) {
	r := l.rig(t)
	r.install(session.CursorSDK, r.bind(session.CursorSDK, map[hook.Name]hook.Reply{hook.BeforeTool: {Decision: hook.Deny, Reason: "DENY-WHY"}}))
	if answer, ran := l.touch(r, tool.Plan{}); ran || !strings.Contains(answer, "DENY-WHY") {
		t.Errorf("ran: %v", ran)
	}
}

func (l cursorLive) failClosed(t *testing.T) {
	for _, closed := range []bool{true, false} {
		r := l.rig(t)
		r.install(session.CursorSDK, r.register(session.CursorSDK, hook.Binding{Command: []string{"/usr/bin/false"}, Events: []hook.Name{hook.BeforeTool}, FailClosed: closed}))
		if _, ran := l.touch(r, tool.Plan{}); ran == closed {
			t.Errorf("fail closed %v: ran %v", closed, ran)
		}
	}
}

func (l cursorLive) exposure(t *testing.T) {
	read, shell := []tool.Target{{Builtin: "read"}}, []tool.Target{{Builtin: "shell"}}
	for name, exposure := range map[string]tool.Exposure{"control": {}, "hide": {Hide: shell}, "show": {Show: read}} {
		plan, err := tool.Expose(session.CursorSDK, exposure, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, ran := l.touch(l.rig(t), plan); ran != (name == "control") {
			t.Errorf("%s: ran %v", name, ran)
		}
	}
}

func (l cursorLive) permission(t *testing.T) {
	r := l.rig(t)
	plan, err := tool.Permit(session.CursorSDK, []tool.Rule{{Target: shell("touch *"), Effect: tool.Deny, Reason: "DENY-WHY"}}, nil)
	r.apply(session.CursorSDK, plan, err)
	if answer, ran := l.touch(r, tool.Plan{}); ran || !strings.Contains(answer, "DENY-WHY") {
		t.Errorf("ran: %v", ran)
	}
}

func (l cursorLive) skill(t *testing.T) {
	r := l.rig(t)
	r.place(session.CursorSDK, skill.User, skill.Source{Description: "in-user-scope"})
	r.place(session.CursorSDK, skill.Project, skill.Source{Description: "in-project-scope"})
	r.place(session.CursorSDK, skill.User, skill.Source{Description: "explicit", InvocationPolicy: skill.ExplicitOnly})
	answer := l.ask(r, tool.Plan{}, "List the exact name of every skill available to you, without opening any file.")
	for text, want := range map[string]bool{"in-user-scope-skill": true, "in-project-scope-skill": true, "explicit-skill": false} {
		if strings.Contains(answer, text) != want {
			t.Errorf("%s offered: %v", text, !want)
		}
	}
}
