//go:build compat

package compat

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// modes are what harnesses run this binary as: <binary> <mode> <directory>
// [surface].
var modes = map[string]func(dir string, surface session.Surface) error{"answer": answer, "guard": guard, "identify": identify, "mcp": serveMCP}

func TestMain(m *testing.M) {
	mode := modes[os.Args[1]]
	if mode == nil {
		os.Exit(m.Run())
	}
	if err := mode(os.Args[2], session.Surface(append(os.Args, "")[3])); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
}

// answer logs each event and replies from replies.json. It continues a turn
// only once.
func answer(dir string, surface session.Surface) error {
	return hook.Serve(surface, os.Stdin, os.Stdout, func(event hook.Event) (hook.Reply, error) {
		// Elsewhere "go tool" finds no module and the hook silently does nothing,
		// which happens when run.ts loses its cwd. Delete this with run.ts.
		runsElsewhere := surface.Harness() == "antigravity" || surface.Harness() == "cursor"
		if at, _ := os.Getwd(); at != event.CWD && !runsElsewhere {
			return hook.Reply{}, fmt.Errorf("runs in %s and not in %s", at, event.CWD)
		}
		log, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return hook.Reply{}, err
		}
		defer log.Close()
		json.NewEncoder(log).Encode(event)
		replies := map[hook.Name]hook.Reply{}
		if err := readJSON(filepath.Join(dir, "replies.json"), &replies); err != nil {
			return hook.Reply{}, err
		}
		if event.Name == hook.Stop && event.Continued {
			return hook.Reply{}, nil
		}
		return replies[event.Name], nil
	})
}

func (r *rig) events() map[hook.Name][]hook.Event {
	seen := map[hook.Name][]hook.Event{}
	file, err := os.Open(filepath.Join(r.home, "events.jsonl"))
	if err != nil {
		return seen
	}
	defer file.Close()
	for lines := bufio.NewScanner(file); lines.Scan(); {
		var event hook.Event
		json.Unmarshal(lines.Bytes(), &event)
		seen[event.Name] = append(seen[event.Name], event)
	}
	return seen
}

// bind registers the answering command with the given replies.
func (r *rig) bind(surface session.Surface, replies map[hook.Name]hook.Reply) hook.Registration {
	r.t.Helper()
	r.writeJSON("replies.json", replies)
	return r.register(surface, hook.Binding{Command: []string{os.Args[0], "answer", r.home, string(surface)},
		Events: []hook.Name{hook.BeforeTool, hook.AfterTool, hook.SessionStart, hook.Stop}})
}

func (r *rig) register(surface session.Surface, b hook.Binding) hook.Registration {
	r.t.Helper()
	b.Name = "apk-compat"
	registration, err := hook.Bind(surface, b)
	if err != nil {
		r.t.Fatal(err)
	}
	return registration
}

// install writes the registration where the harness reads it, merging a shared
// file as an installer would.
func (r *rig) install(surface session.Surface, registration hook.Registration) {
	r.t.Helper()
	path, err := hook.Resolve(surface, r.scope, "apk-compat", host.Roots{Home: r.home, Project: r.work})
	if err != nil {
		r.t.Fatal(err)
	}
	name, _ := filepath.Rel(r.home, path)
	if !registration.Shared {
		r.write(name, registration.Content)
		return
	}
	merged := map[string]any{}
	readJSON(path, &merged)
	json.Unmarshal([]byte(registration.Content), &merged)
	r.writeJSON(name, merged)
}

// launch starts a session of a surface with the hook loaded and OPEN-0 sent.
type launch struct {
	surface session.Surface
	rig     func(*testing.T) *rig
	start   func(*rig, hook.Registration)
	tool    func(command string) reply
}

// project checks that the project-scope location is read too.
func (l launch) project(t *testing.T) {
	r := l.rig(t)
	r.scope = "project"
	l.start(r, r.bind(l.surface, nil))
	r.wait("a stop event", func() bool { return len(r.events()[hook.Stop]) > 0 })
}

// additions checks observation, added context, and one continuation.
func (l launch) additions(t *testing.T) {
	r := l.rig(t)
	r.m.script = []reply{l.tool("echo TOOL-OUT"), {Text: "one"}, {Text: "two"}}
	l.start(r, r.bind(l.surface, map[hook.Name]hook.Reply{
		hook.SessionStart: {Context: "START-CONTEXT"}, hook.AfterTool: {Context: "AFTER-CONTEXT"}, hook.Stop: {Continue: "KEEP-GOING"}}))
	r.m.call(2)
	r.wait("the second stop", func() bool { return len(r.events()[hook.Stop]) == 2 })
	events := r.events()
	log, _ := os.ReadFile(filepath.Join(r.home, "events.jsonl"))
	t.Logf("events:\n%s", log)
	t.Log("start:", r.m.around(0, "START-CONTEXT"))
	t.Log("after:", r.m.around(1, "AFTER-CONTEXT"))
	t.Log("stop:", r.m.around(2, "KEEP-GOING"))
	if !r.m.has(0, "START-CONTEXT") {
		t.Error("the session start context missed the first request")
	}
	if !r.m.has(1, "AFTER-CONTEXT") || !r.m.has(1, "TOOL-OUT") {
		t.Error("the tool result lost its output or the added context")
	}
	if !r.m.has(2, "KEEP-GOING") {
		t.Error("the turn did not continue with the input")
	}
	if events[hook.Stop][0].Continued || !events[hook.Stop][1].Continued {
		t.Error("the second stop does not know the turn was continued")
	}
	for _, seen := range events {
		if seen[0].ID == "" || seen[0].Harness != l.surface.Harness() || seen[0].CWD != r.work {
			t.Errorf("identity or directory: %+v", seen[0])
		}
	}
	if len(events) != 4 || events[hook.BeforeTool][0].Tool.Name == "" || len(events[hook.AfterTool][0].Result) == 0 {
		t.Errorf("events: %+v", events)
	}
}

// deny checks that a denial stops the call and tells the agent why, and that
// one that does not say why stops it too.
func (l launch) deny(t *testing.T) {
	for _, reason := range []string{"DENY-WHY", " "} {
		r := l.rig(t)
		r.m.script = []reply{l.tool("touch " + r.home + "/ran"), {Text: "one"}}
		l.start(r, r.bind(l.surface, map[hook.Name]hook.Reply{hook.BeforeTool: {Decision: hook.Deny, Reason: reason}}))
		if !r.m.has(1, reason) || r.exists("ran") {
			t.Errorf("ran: %v, reason: %s", r.exists("ran"), r.m.around(1, reason))
		}
	}
}

func claudeRigAsking(t *testing.T) *rig {
	r := claudeRig(t)
	r.writeJSON(".claude/settings.json", map[string]any{"permissions": map[string]any{"defaultMode": "default"}})
	return r
}

func startClaudeStream(r *rig, registration hook.Registration) {
	w := claudeStream(r, registration.Flag, r.write("hook.json", registration.Content))
	worker(r, session.ClaudeStreamJSON, w)("next_action", "user", "OPEN-0")
}

func TestClaudeStreamHook(t *testing.T) {
	l := launch{session.ClaudeStreamJSON, claudeRig, startClaudeStream, claudeTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("fail closed", l.failClosed)
	t.Run("resume", func(t *testing.T) {
		l.resume(t, func(r *rig, registration hook.Registration, id string) {
			w := claudeStream(r, registration.Flag, filepath.Join(r.home, "hook.json"), "--resume", id)
			worker(r, session.ClaudeStreamJSON, w)("next_action", "user", "AGAIN-1")
		})
	})
	l.rig = claudeRigAsking
	t.Run("approve", l.approve)
	l.rig, l.start = claudeRig, func(r *rig, registration hook.Registration) {
		w := claudeStream(r, "--permission-prompt-tool", "stdio", registration.Flag, r.write("hook.json", registration.Content))
		worker(r, session.ClaudeStreamJSON, w)("next_action", "user", "OPEN-0")
	}
	t.Run("ask", func(t *testing.T) { l.ask(t, true) })
}

func TestClaudeInteractiveHook(t *testing.T) {
	l := launch{session.ClaudeCode, claudeRig, func(r *rig, registration hook.Registration) {
		r.install(session.ClaudeCode, registration)
		r.terminal("claude", "OPEN-0")
	}, claudeTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("project", l.project)
	t.Run("fail closed", l.failClosed)
	t.Run("resume", func(t *testing.T) {
		l.resume(t, func(r *rig, _ hook.Registration, id string) { r.terminal("claude", "--resume", id) })
	})
	t.Run("ask", func(t *testing.T) { l.ask(t, false) })
	l.rig = claudeRigAsking
	t.Run("approve", l.approve)
}

// approve checks that approval grants a permission that passing does not. The
// harness is set up to ask, and nobody answers.
func (l launch) approve(t *testing.T) {
	for _, decision := range []hook.Decision{hook.Approve, hook.Pass} {
		r := l.rig(t)
		r.m.script = []reply{l.tool("touch " + r.home + "/ran"), {Text: "one"}}
		l.start(r, r.bind(l.surface, map[hook.Name]hook.Reply{hook.BeforeTool: {Decision: decision, Reason: "ok"}}))
		if decision == hook.Approve {
			r.m.call(1)
		} else {
			r.wait("the hook", func() bool { return len(r.events()[hook.BeforeTool]) > 0 })
			r.settle()
		}
		if ran := r.exists("ran"); ran != (decision == hook.Approve) {
			t.Errorf("decision %q: ran %v", decision, ran)
		}
	}
}

// ask checks that a request for approval stops a call the harness would run
// unasked. A worker's host approves it, and nobody answers a terminal.
func (l launch) ask(t *testing.T, worker bool) {
	r := l.rig(t)
	r.m.script = []reply{l.tool("touch " + r.home + "/ran"), {Text: "one"}}
	l.start(r, r.bind(l.surface, map[hook.Name]hook.Reply{hook.BeforeTool: {Decision: hook.Ask, Reason: "ASK-WHY"}}))
	if worker {
		r.m.call(1)
	} else {
		r.wait("the hook", func() bool { return len(r.events()[hook.BeforeTool]) > 0 })
		r.settle()
	}
	if asked := r.asked.Load(); r.exists("ran") != worker || worker && asked != 1 || !worker && r.m.count() != 1 {
		t.Errorf("ran %v after %d requests and %d model calls", r.exists("ran"), asked, r.m.count())
	}
}

func TestPiRPCHook(t *testing.T) {
	l := launch{session.PiRPC, piRig, func(r *rig, registration hook.Registration) {
		w := piRPC(r, registration.Flag, r.write("hook.ts", registration.Content))
		worker(r, session.PiRPC, w)("next_action", "user", "OPEN-0")
	}, piTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("fail closed", l.failClosed)
	t.Run("resume", func(t *testing.T) {
		l.resume(t, func(r *rig, registration hook.Registration, id string) {
			piRPC(r, registration.Flag, filepath.Join(r.home, "hook.ts"), "--session", id)
		})
	})
	t.Run("ask", func(t *testing.T) { l.ask(t, true) })
}

func TestPiInteractiveHook(t *testing.T) {
	l := launch{session.Pi, piRig, func(r *rig, registration hook.Registration) {
		r.install(session.Pi, registration)
		r.terminal("pi", "OPEN-0")
	}, piTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("project", l.project)
	t.Run("fail closed", l.failClosed)
	t.Run("resume", func(t *testing.T) {
		l.resume(t, func(r *rig, _ hook.Registration, id string) { r.terminal("pi", "--session", id) })
	})
	t.Run("ask", func(t *testing.T) { l.ask(t, false) })
}

func TestAntigravityACPHook(t *testing.T) {
	l := launch{session.AntigravityACP, agyRig, func(r *rig, registration hook.Registration) {
		r.install(session.AntigravityACP, registration)
		worker(r, session.AntigravityACP, agyACP(r))("next_action", "user", "OPEN-0")
	}, agyTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("project", l.project)
	t.Run("ask", func(t *testing.T) { l.ask(t, true) })
	t.Run("approve", func(t *testing.T) {
		for decision, asked := range map[hook.Decision]int32{hook.Approve: 0, hook.Pass: 1} {
			r := agyRigAsking(t)
			r.m.script = []reply{agyTool("touch " + r.home + "/ran"), {Text: "one"}}
			l.start(r, r.bind(l.surface, map[hook.Name]hook.Reply{hook.BeforeTool: {Decision: decision}}))
			r.m.call(1)
			if got := r.asked.Load(); got != asked || !r.exists("ran") {
				t.Errorf("decision %q: asked %d times, ran %v", decision, got, r.exists("ran"))
			}
		}
	})
}

func TestAntigravityInteractiveHook(t *testing.T) {
	l := launch{session.AntigravityCLI, agyRig, func(r *rig, registration hook.Registration) {
		r.install(session.AntigravityCLI, registration)
		r.terminal("agy", "--no-server", "-i", "OPEN-0")
	}, agyTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("project", l.project)
	l.rig = agyRigAsking
	t.Run("approve", l.approve)
	l.rig = agyRigAllowing
	t.Run("ask", func(t *testing.T) { l.ask(t, false) })
}

func TestOpenCodeHook(t *testing.T) {
	l := launch{session.OpenCode, openCodeRig, func(r *rig, registration hook.Registration) {
		r.install(session.OpenCode, registration)
		id := startOpenCode(r)
		r.interactive(id)("next_action", "user", "OPEN-0")
	}, openCodeTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("project", l.project)
	t.Run("fail closed", l.failClosed)
	t.Run("resume", func(t *testing.T) {
		l.resume(t, func(r *rig, _ hook.Registration, id string) {
			r.stopAll()
			serveOpenCode(r)
			r.interactive(session.Identity{Harness: "opencode", ID: id})("next_action", "user", "AGAIN-1")
		})
	})
	t.Run("ask", func(t *testing.T) { l.ask(t, false) })
	l.rig = openCodeRigAsking
	t.Run("approve", l.approve)
}

// Codex Desktop runs its threads in the App Server of the same bundled CLI.
// This starts that CLI directly, so Desktop's own hook trust is not covered.
func TestCodexHook(t *testing.T) {
	l := launch{session.CodexDesktop, codexRig, func(r *rig, registration hook.Registration) {
		r.install(session.CodexDesktop, registration)
		r.codexExec("OPEN-0")
	}, codexTool}
	t.Run("additions", l.additions)
	t.Run("deny", l.deny)
	t.Run("fail open", l.failOpen)
	t.Run("project", l.project)
	t.Run("resume", func(t *testing.T) {
		l.resume(t, func(r *rig, _ hook.Registration, id string) { r.codexExec("AGAIN-1", "resume", id) })
	})
	l.start = func(r *rig, registration hook.Registration) {
		r.install(session.CodexDesktop, registration)
		r.codexExec("OPEN-0", "-c", `approval_policy="on-request"`, "-c", `sandbox_mode="read-only"`)
	}
	l.tool = func(command string) reply {
		return reply{Tool: "exec_command", Args: map[string]any{"cmd": command, "sandbox_permissions": "require_escalated", "justification": "test"}}
	}
	t.Run("approve", l.approve)
}

// failClosed checks that a command that fails blocks the call when the binding
// asks for it.
func (l launch) failClosed(t *testing.T) { l.fail(t, true, "exit 1") }

// failOpen checks that a command that fails lets the call run. Claude Code and
// Codex refuse it on exit code 2, which a Go program that panics ends with, if
// native loses its "|| exit 1". Delete this with that suffix.
func (l launch) failOpen(t *testing.T) { l.fail(t, false, "echo panic >&2; exit 2") }

func (l launch) fail(t *testing.T, closed bool, script string) {
	r := l.rig(t)
	r.m.script = []reply{l.tool("touch " + r.home + "/ran"), {Text: "one"}}
	l.start(r, r.register(l.surface, hook.Binding{Command: []string{"sh", "-c", script}, Events: []hook.Name{hook.BeforeTool}, FailClosed: closed}))
	r.m.call(1)
	if ran := r.exists("ran"); ran == closed {
		t.Errorf("ran %v", ran)
	}
}

// resume checks that a session opened again reports it. again reopens it and,
// where the harness needs a turn to start the session, prompts it.
func (l launch) resume(t *testing.T, again func(*rig, hook.Registration, string)) {
	r := l.rig(t)
	registration := r.bind(l.surface, nil)
	l.start(r, registration)
	r.wait("the first turn", func() bool { return len(r.events()[hook.Stop]) == 1 })
	first := r.events()[hook.SessionStart][0]
	again(r, registration, first.ID)
	r.wait("the second start", func() bool { return len(r.events()[hook.SessionStart]) > 1 })
	second := r.events()[hook.SessionStart][1]
	if first.Resumed == nil || *first.Resumed || second.Resumed == nil || !*second.Resumed || second.ID != first.ID {
		t.Errorf("first %+v, second %+v", first, second)
	}
}
