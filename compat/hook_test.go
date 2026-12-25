//go:build compat

package compat

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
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

// answer logs one real hook event and adds context to a single turn.
func answer(dir string, surface session.Surface) error {
	return hook.Serve(surface, os.Stdin, os.Stdout, func(event hook.Event) (hook.Reply, error) {
		// Elsewhere "go tool" finds no module and the hook silently does nothing,
		// which happens when run.ts loses its cwd. Delete this with run.ts.
		runsElsewhere := slices.Contains([]string{"antigravity", "cursor", "hermes"}, surface.Harness())
		if at, _ := os.Getwd(); at != event.CWD && !runsElsewhere {
			return hook.Reply{}, fmt.Errorf("runs in %s and not in %s", at, event.CWD)
		}
		log, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return hook.Reply{}, err
		}
		defer log.Close()
		if err := json.NewEncoder(log).Encode(event); err != nil {
			return hook.Reply{}, err
		}
		if surface == session.CursorSDK || surface == session.Hermes {
			return hook.Reply{}, nil // the offline run of one ends by cancellation, and the other reads no answer but to BeforeTool
		}
		switch event.Name {
		case hook.SessionStart:
			if surface.Harness() == "grok" {
				return hook.Reply{}, nil // it reads no answer
			}
			return hook.Reply{Context: "START-CONTEXT"}, nil
		case hook.AfterTool:
			return hook.Reply{Context: "AFTER-CONTEXT"}, nil
		case hook.Stop:
			if !event.Continued {
				return hook.Reply{Continue: "KEEP-GOING"}, nil
			}
		}
		return hook.Reply{}, nil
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

// install merges the binding into the same files a consumer would use.
func (r *rig) install(surface session.Surface, scope, command string, events ...hook.Name) hook.Binding {
	r.t.Helper()
	binding := hook.Binding{Name: "apk-compat", Command: []string{os.Args[0], command, r.home, string(surface)}, Events: events}
	registration, err := hook.Bind(surface, binding)
	if err != nil {
		r.t.Fatal(err)
	}
	path, err := hook.Resolve(surface, scope, binding.Name, hook.Roots{Home: r.home, Project: r.work})
	if err != nil {
		r.t.Fatal(err)
	}
	name, _ := filepath.Rel(r.home, path)
	if !registration.Shared {
		r.write(name, registration.Content)
		return binding
	}
	merged := map[string]any{}
	readJSON(path, &merged)
	json.Unmarshal([]byte(registration.Content), &merged)
	r.writeJSON(name, merged)
	return binding
}

// A renamed event can leave an installed hook reported ready but silent.
// A lost result field hides output from the hook even if the model sees it.
// Retire with project binding support, and the readiness check with hook.Check.
func (r *rig) lifecycle(surface session.Surface, call func(string) reply, start func()) {
	r.t.Helper()
	r.write("work/marker", "TOOL-OUT\n")
	r.m.script = []reply{call("cat marker"), {Text: "one"}, {Text: "two"}}
	binding := r.install(surface, "project", "answer", hook.BeforeTool, hook.AfterTool, hook.SessionStart, hook.Stop)
	start()
	r.wait("the continued turn to stop", func() bool { return len(r.events()[hook.Stop]) >= 2 })
	seen := r.events()
	list, err := hook.Check(context.Background(), surface, "project", binding, hook.Roots{Home: r.home, Project: r.work}, r.work)
	if err != nil {
		r.t.Fatal(err)
	}
	r.observed(list, seen, hook.BeforeTool)
	r.observed(list, seen, hook.AfterTool)
	r.observed(list, seen, hook.SessionStart)
	r.observed(list, seen, hook.Stop)
	if result := seen[hook.AfterTool][0].Result; !strings.Contains(string(result), "TOOL-OUT") {
		r.t.Errorf("the hook lost the tool output: %s", result)
	}
	if surface.Harness() != "grok" && !r.m.has(0, "START-CONTEXT") || !r.m.has(1, "TOOL-OUT") || !r.m.has(1, "AFTER-CONTEXT") {
		r.t.Error("the model lost session context, tool output or the hook addition")
	}
	if !r.m.has(2, "KEEP-GOING") || !seen[hook.Stop][1].Continued {
		r.t.Error("the follow-up was not delivered as a continuation")
	}
	r.identified(surface, seen[hook.BeforeTool][0])
}

func (r *rig) observed(list []hook.Readiness, seen map[hook.Name][]hook.Event, name hook.Name) {
	r.t.Helper()
	if len(seen[name]) == 0 || !slices.ContainsFunc(list, func(v hook.Readiness) bool { return v.Event == name && v.State == hook.Ready }) {
		r.t.Fatalf("%s: readiness %+v, events %+v", name, list, seen[name])
	}
}

// A stale shell alias or input key points a consumer's rule at the wrong
// command. Delete with shell identification on this harness.
func (r *rig) identified(surface session.Surface, event hook.Event) {
	r.t.Helper()
	want := tool.Target{Builtin: "shell", Command: "cat marker"}
	if event.Tool == nil || !slices.Contains(tool.Names(surface, want, nil), event.Tool.Name) {
		r.t.Fatalf("unrecognized shell event: %+v", event)
	}
	if got := tool.Identify(surface, event.Tool.Call, nil); !slices.Equal(got, []tool.Target{want}) {
		r.t.Errorf("identified %s as %+v", event.Tool.Name, got)
	}
}

// Checking only the first command, or losing the fallback reason on Codex
// Desktop, lets touch write to disk. Delete with BeforeTool denial support.
func (r *rig) deny(surface session.Surface, call func(string) reply, reason string) {
	r.m.script = []reply{call("cd . && touch denied")}
	r.guard(surface, []tool.Rule{{Target: tool.Target{Builtin: "shell", Command: "touch *"}, Effect: tool.Deny, Reason: reason}})
}

func (r *rig) denied(request int) {
	r.t.Helper()
	if !r.m.has(request, "DENIED") || r.exists("work/denied") {
		r.t.Errorf("missing denial or command ran: %v", r.exists("work/denied"))
	}
}

func TestClaudeInteractiveHook(t *testing.T) {
	r := claudeRig(t)
	r.lifecycle(session.ClaudeCode, claudeTool, func() { r.terminal("claude", "OPEN-0") })
}

func TestClaudeStreamDeny(t *testing.T) {
	r := claudeRig(t)
	r.deny(session.ClaudeStreamJSON, claudeTool, "DENIED")
	r.prompt(claudeStream(r))
	r.denied(1)
}

func TestPiInteractiveHook(t *testing.T) {
	r := piRig(t)
	r.lifecycle(session.Pi, piTool, func() { r.terminal("pi", "OPEN-0") })
}

func TestAntigravityACPHook(t *testing.T) {
	r := agyRig(t)
	r.lifecycle(session.AntigravityACP, agyTool, func() { r.prompt(agyACP(r)) })
}

func TestAntigravityACPDeny(t *testing.T) {
	r := agyRig(t)
	r.deny(session.AntigravityACP, agyTool, "DENIED")
	r.prompt(agyACP(r))
	r.denied(1)
}

func TestOpenCodeHook(t *testing.T) {
	r := openCodeRig(t)
	r.lifecycle(session.OpenCode, openCodeTool, func() { r.promptOpenCode() })
}

func TestOpenCodeDeny(t *testing.T) {
	r := openCodeRig(t)
	r.deny(session.OpenCode, openCodeTool, "DENIED")
	r.promptOpenCode()
	r.denied(1)
}

func TestGrokInteractiveHook(t *testing.T) {
	r := grokRig(t)
	r.lifecycle(session.GrokCLI, grokTool, func() { r.terminal("grok", "--trust", "--always-approve", "OPEN-0") })
}

func TestGrokACPDeny(t *testing.T) {
	r := grokRig(t)
	r.deny(session.GrokACP, grokTool, "DENIED")
	r.prompt(grokACP(r))
	r.denied(1)
}

// Hermes takes no answer but to BeforeTool, so this is lifecycle without them.
func TestHermesHook(t *testing.T) {
	r := hermesRig(t)
	r.write("work/marker", "TOOL-OUT\n")
	r.m.script = []reply{hermesTool("cat marker")}
	binding := r.install(session.Hermes, "user", "answer", hook.BeforeTool, hook.AfterTool, hook.SessionStart, hook.Stop)
	r.approveHermes()
	r.send(startHermes(r), "OPEN-0")
	r.wait("the turn to stop", func() bool { return len(r.events()[hook.Stop]) > 0 })
	seen := r.events()
	list, err := hook.Check(t.Context(), session.Hermes, "user", binding, hook.Roots{Home: r.home}, r.work)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range binding.Events {
		r.observed(list, seen, name)
	}
	if result := seen[hook.AfterTool][0].Result; !strings.Contains(string(result), "TOOL-OUT") {
		t.Errorf("the hook lost the tool output: %s", result)
	}
	r.identified(session.Hermes, seen[hook.BeforeTool][0])
}

func (r *rig) trustedTurn() {
	r.trustCodexHooks()
	r.codexServer(map[string]any{})
}

func TestCodexHook(t *testing.T) {
	r := codexRig(t)
	r.lifecycle(session.CodexDesktop, codexTool, r.trustedTurn)
}

func TestCodexDeny(t *testing.T) {
	r := codexRig(t)
	r.deny(session.CodexDesktop, codexTool, "")
	r.trustedTurn()
	r.m.call(1)
	if r.exists("work/denied") {
		t.Fatal("a denial without a reason let the command run")
	}
}
