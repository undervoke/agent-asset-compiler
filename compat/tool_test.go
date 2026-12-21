//go:build compat

package compat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/internal/codex"
	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// marks is the MCP server of serveMCP, registered under another name. Some
// harnesses replace the hyphens in names, which makes two of the tools alike.
var marks = []tool.Server{{Name: "marks", As: "my-marks", Tools: []string{"alpha-tool", "alpha_tool", "beta-tool"}}}

// builtins are the common names of built-in tools.
var builtins = []string{"read", "write", "edit", "shell", "grep", "glob", "web_search", "web_fetch", "subagent"}

func markTool(name string) tool.Target { return tool.Target{Server: "marks", Tool: name} }

func shell(pattern string) tool.Target { return tool.Target{Builtin: "shell", Command: pattern} }

// apply installs a plan as a consumer would, and returns the launch options.
func (r *rig) apply(surface session.Surface, plan tool.Plan, err error) []string {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
	report, _ := json.Marshal(plan)
	r.t.Logf("plan: %s", report)
	for _, s := range plan.Settings {
		path, err := tool.Resolve(surface, r.scope, s.File, "apk-compat", host.Roots{Home: r.home, Project: r.work})
		if err != nil {
			r.t.Fatal(err)
		}
		name, _ := filepath.Rel(r.home, path)
		switch {
		case s.File == "rules":
			r.write(name, s.Value.(string))
		case strings.HasSuffix(path, ".toml"):
			r.toml(name, s.Value, s.Key...)
		default:
			r.merge(name, s.Value, s.Key...)
		}
	}
	if len(plan.Guard) > 0 {
		r.writeJSON("guard.json", plan.Guard)
		r.install(surface, r.register(surface, hook.Binding{Command: []string{os.Args[0], "guard", r.home, string(surface)}, Events: []hook.Name{hook.BeforeTool}}))
	}
	return plan.Args
}

// guard answers as a consumer's hook command does: <binary> guard <surface> <directory>.
func guard(dir string, surface session.Surface) error {
	var rules []tool.Rule
	if err := readJSON(filepath.Join(dir, "guard.json"), &rules); err != nil {
		return err
	}
	return hook.Serve(surface, os.Stdin, os.Stdout, hook.Guard(surface, rules, nil))
}

// merge sets a value in a JSON file, adding to a list that is there.
func (r *rig) merge(name string, value any, key ...string) {
	config := map[string]any{}
	readJSON(filepath.Join(r.home, name), &config)
	encoded, _ := json.Marshal(value)
	json.Unmarshal(encoded, &value)
	at := config
	for _, k := range key[:len(key)-1] {
		if at[k] == nil {
			at[k] = map[string]any{}
		}
		at = at[k].(map[string]any)
	}
	last := key[len(key)-1]
	if list, ok := at[last].([]any); ok {
		value = append(list, value.([]any)...)
	}
	at[last] = value
	r.writeJSON(name, config)
}

func (r *rig) markServer() map[string]any {
	return map[string]any{"command": os.Args[0], "args": []string{"mcp", r.home}}
}

// workbench is one surface with the marks server registered.
type workbench struct {
	surface session.Surface
	rig     func(*testing.T) *rig // runs calls without asking
	asking  func(*testing.T) *rig // asks before a shell or MCP call
	start   func(r *rig, args []string)
	shell   func(command string) reply
	// mark calls a tool of the server under its literal name on the surface.
	mark func(tool string) reply
	// look makes the harness list the MCP tools in the next request, or waits
	// until they are connected.
	look reply
	// builtin is a tool that can be hidden and its name in a request.
	builtin, native string
	// absent built-ins depend on a model or configuration the rig lacks.
	absent []string
}

// builtins checks that the harness still offers its tools under the names APK
// translates them to.
func (b workbench) builtins(t *testing.T) {
	var all []tool.Target
	for _, name := range builtins {
		all = append(all, tool.Target{Builtin: name})
	}
	r := b.rig(t)
	r.m.script = []reply{b.look, {Text: "end"}}
	plan, err := tool.Expose(b.surface, tool.Exposure{Show: all}, nil)
	b.start(r, r.apply(b.surface, plan, err))
	for _, target := range all {
		names := tool.Names(b.surface, target, nil)
		offered := slices.ContainsFunc(names, func(name string) bool { return r.m.has(1, `"`+name+`"`) || r.m.has(1, `\n`+name+`\n`) })
		if len(names) > 0 && offered == slices.Contains(b.absent, target.Builtin) {
			t.Errorf("%s as %v: offered %v", target.Builtin, names, offered)
		}
	}
}

// identity checks that hooks see direct and wrapped calls as the targets a
// rule names.
func (b workbench) identity(t *testing.T) {
	r := b.rig(t)
	r.m.script = []reply{b.look, b.mark("alpha-tool"), b.shell("echo IDENTITY"), {Text: "end"}}
	r.install(b.surface, r.bind(b.surface, nil))
	b.start(r, nil)
	r.m.call(3)
	want := map[tool.Target]bool{markTool("alpha-tool"): true, shell("echo IDENTITY"): true}
	for _, event := range r.events()[hook.BeforeTool] {
		for _, target := range tool.Identify(b.surface, event.Tool.Call, marks) {
			delete(want, target)
		}
	}
	if len(want) != 0 {
		t.Errorf("not identified: %v in %+v", want, r.events()[hook.BeforeTool])
	}
}

// exposure checks that a hidden tool is neither discoverable nor callable, and
// that its neighbors are. The control asks for what no harness can do, which
// must hide nothing.
func (b workbench) exposure(t *testing.T) {
	for name, exposure := range map[string]tool.Exposure{
		"control": {Show: []tool.Target{shell("echo")}},
		"hide":    {Hide: []tool.Target{markTool("alpha-tool"), {Builtin: b.builtin}}},
		"show":    {Show: []tool.Target{markTool("beta-tool")}},
	} {
		t.Run(name, func(t *testing.T) {
			if b.builtin == "" && name == "hide" {
				exposure.Hide = exposure.Hide[:1]
			}
			hidden := name != "control"
			r := b.rig(t)
			r.m.script = []reply{b.look, b.mark("alpha-tool"), b.mark("beta-tool"), {Text: "end"}}
			plan, err := tool.Expose(b.surface, exposure, marks)
			b.start(r, r.apply(b.surface, plan, err))
			r.m.call(3)
			if r.m.has(1, "alpha-tool") == hidden || !r.m.has(1, "beta-tool") {
				t.Errorf("discoverable: alpha %v, beta %v", r.m.has(1, "alpha-tool"), r.m.has(1, "beta-tool"))
			}
			if r.exists("ran-alpha-tool") == hidden || !r.exists("ran-beta-tool") {
				t.Errorf("ran: alpha %v, beta %v", r.exists("ran-alpha-tool"), r.exists("ran-beta-tool"))
			}
			if b.builtin != "" && r.m.has(1, `"`+b.native+`"`) == (name == "hide") {
				t.Errorf("%s offered: %v", b.native, name == "hide")
			}
		})
	}
}

// permission checks that allowing skips the question and denying holds, also
// inside a compound command and for tools of an allowed server that nothing
// describes.
func (b workbench) permission(t *testing.T) {
	r := b.asking(t)
	r.m.script = []reply{b.look,
		b.shell("cp README.md allowed"),
		b.shell("cd . && mkdir denied"),
		b.shell("cd . && touch any.glob"),
		b.mark("alpha-tool"), b.mark("beta-tool"), b.mark("alpha_tool"), {Text: "end"}}
	mark := func(name string) tool.Target { return tool.Target{Server: "my-marks", Tool: name} }
	plan, err := tool.Permit(b.surface, []tool.Rule{
		{Target: shell("cp *"), Effect: tool.Allow}, {Target: shell("mkdir *"), Effect: tool.Deny, Reason: "DENY-WHY"},
		{Target: shell("touch *.glob"), Effect: tool.Deny},
		{Target: mark(""), Effect: tool.Allow}, {Target: mark("alpha-tool"), Effect: tool.Deny}, {Target: mark("beta-tool"), Effect: tool.Deny},
		{Target: shell("ls *"), Effect: tool.Allow}, {Target: shell("sleep *"), Effect: tool.Allow}}, nil)
	b.start(r, r.apply(b.surface, plan, err))
	r.m.call(7)
	for mark, want := range map[string]bool{"work/allowed": true, "work/denied": false, "work/any.glob": false, "ran-alpha-tool": false, "ran-beta-tool": false, "ran-alpha_tool": true} {
		if r.exists(mark) != want {
			t.Errorf("%s: %v\n%s", mark, !want, r.m.around(7, "OPEN-0"))
		}
	}
	if n := r.asked.Load(); n != 0 {
		t.Errorf("asked %d times", n)
	}
}

// assignment checks that a worker's host still decides about an allowed command
// under a variable, which can change what the command runs.
func (b workbench) assignment(t *testing.T) {
	r := b.asking(t)
	r.m.script = []reply{b.shell("touch ok-bare"), b.shell("APK_CASE=1 touch ok-assigned"), {Text: "end"}}
	plan, err := tool.Permit(b.surface, []tool.Rule{{Target: shell("touch ok*"), Effect: tool.Allow}}, nil)
	b.start(r, r.apply(b.surface, plan, err))
	r.m.call(2)
	if n := r.asked.Load(); n != 1 || !r.exists("work/ok-bare") {
		t.Errorf("asked %d times", n)
	}
}

// ask checks that a command and an MCP call the harness would run wait for a
// decision even if a looser rule allows them, and run once approved. approve answers one request; without it the
// worker's host does.
func (b workbench) ask(t *testing.T, approve func(*rig)) {
	r := b.rig(t)
	r.m.script = []reply{b.look, b.shell("mkdir asked"), b.mark("beta-tool"), {Text: "end"}}
	plan, err := tool.Permit(b.surface, []tool.Rule{{Target: shell("mkdir *ed"), Effect: tool.Allow}, {Target: shell("mkdir *"), Effect: tool.Ask, Reason: "ASK-WHY"},
		{Target: tool.Target{Server: "marks"}, Effect: tool.Ask}}, marks)
	b.start(r, r.apply(b.surface, plan, err))
	for n, mark := range []string{"work/asked", "ran-beta-tool"} {
		r.m.call(n + 1)
		if approve != nil {
			r.settle()
			if r.m.count() != n+2 || r.exists(mark) {
				t.Fatalf("%s did not wait for a decision", mark)
			}
			approve(r)
		}
		r.m.call(n + 2)
		if !r.exists(mark) || approve == nil && r.asked.Load() != int32(n+1) {
			t.Errorf("%s: ran %v after %d requests", mark, r.exists(mark), r.asked.Load())
		}
	}
}

// pressEnter takes the first choice of a prompt, which approves once.
func pressEnter(r *rig) { r.press("Enter") }

func TestClaudeStreamTool(t *testing.T) {
	b := claudeBench(session.ClaudeStreamJSON)
	b.start = func(r *rig, args []string) {
		r.writeJSON("mcp.json", map[string]any{"mcpServers": map[string]any{"my-marks": r.markServer()}})
		w := claudeStream(r, append([]string{"--permission-prompt-tool", "stdio", "--mcp-config", filepath.Join(r.home, "mcp.json")}, args...)...)
		worker(r, session.ClaudeStreamJSON, w)("next_action", "user", "OPEN-0")
	}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	t.Run("assignment", b.assignment)
	t.Run("ask", func(t *testing.T) { b.ask(t, nil) })
}

func TestClaudeInteractiveTool(t *testing.T) {
	b := claudeBench(session.ClaudeCode)
	b.absent = []string{"grep", "glob"}
	b.start = func(r *rig, _ []string) {
		r.registerJSON(".claude.json")
		r.terminal("claude", "OPEN-0")
	}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	t.Run("ask", func(t *testing.T) { b.ask(t, pressEnter) })
}

func claudeBench(surface session.Surface) workbench {
	return workbench{surface: surface, asking: claudeRigAsking, shell: claudeTool, look: claudeTool("sleep 1"), builtin: "write", native: "Write",
		rig: func(t *testing.T) *rig {
			r := claudeRig(t)
			r.merge(".claude/settings.json", []string{"mcp__my-marks"}, "permissions", "allow")
			return r
		},
		mark: func(tool string) reply { return reply{Tool: "mcp__my-marks__" + tool} }}
}

func TestPiRPCTool(t *testing.T) {
	b := piBench(session.PiRPC)
	b.start = func(r *rig, args []string) {
		r.registerJSON(".pi/agent/mcp.json")
		worker(r, session.PiRPC, piRPC(r, args...))("next_action", "user", "OPEN-0")
	}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	t.Run("ask", func(t *testing.T) { b.ask(t, nil) })
}

func TestPiInteractiveTool(t *testing.T) {
	b := piBench(session.Pi)
	b.start = func(r *rig, _ []string) {
		r.registerJSON(".pi/agent/mcp.json")
		r.terminal("pi", "OPEN-0")
	}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	t.Run("ask", func(t *testing.T) { b.ask(t, pressEnter) })
}

func piBench(surface session.Surface) workbench {
	script := func(code string) reply { return reply{Tool: "codemode", Args: map[string]any{"code": code}} }
	names := map[string]string{"alpha-tool": "alpha_tool_a19805bf", "alpha_tool": "alpha_tool_8266cd6e", "beta-tool": "beta_tool"}
	return workbench{surface: surface, rig: piRig, asking: piRig, shell: piTool, builtin: "write", native: "write",
		look: script("return api('mcp__my_marks')"),
		mark: func(tool string) reply { return script("return await tools.mcp__my_marks__" + names[tool] + "({})") }}
}

func TestOpenCodeTool(t *testing.T) {
	script := func(code string) reply { return reply{Tool: "execute", Args: map[string]any{"code": code}} }
	var id session.Identity
	b := workbench{surface: session.OpenCode, rig: openCodeRig, builtin: "web_fetch", native: "webfetch",
		asking: func(t *testing.T) *rig {
			r := openCodeRigAsking(t)
			r.merge(".config/opencode/opencode.json", []any{map[string]string{"action": "my-marks_*", "resource": "*", "effect": "ask"}}, "permissions")
			return r
		},
		start: func(r *rig, _ []string) {
			r.merge(".config/opencode/opencode.json", map[string]any{"type": "local", "command": []string{os.Args[0], "mcp", r.home}}, "mcp", "servers", "my-marks")
			id = startOpenCode(r)
			r.interactive(id)("next_action", "user", "OPEN-0")
		},
		shell: openCodeTool, look: script("return await search({query:'mark'})"),
		mark: func(tool string) reply { return script("return await tools['my-marks']['" + tool + "']({})") }}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	t.Run("ask", func(t *testing.T) { b.ask(t, func(r *rig) { r.approveOpenCode(id) }) })
}

func TestCodexTool(t *testing.T) {
	// alpha_tool is only called where alpha-tool is disabled, which frees the name.
	names := map[string]string{"alpha-tool": "alpha_tool_8ac9d2502aed", "alpha_tool": "alpha_tool", "beta-tool": "beta_tool"}
	b := workbench{surface: session.CodexDesktop, shell: codexTool, look: codexTool("sleep 1"), builtin: "web_search", native: "web_search",
		rig: codexRig, asking: codexRigAsking, absent: []string{"write", "edit"},
		start: func(r *rig, _ []string) {
			r.registerCodex()
			r.codexExec("OPEN-0")
		},
		mark: func(tool string) reply { return reply{Tool: names[tool], Namespace: "mcp__my_marks"} }}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	b.start = func(r *rig, _ []string) {
		r.registerCodex()
		r.terminal(codex.Executable, "--dangerously-bypass-hook-trust", "OPEN-0")
	}
	b.rig = func(t *testing.T) *rig { return codexRigWith(t, "on-request", "danger-full-access") }
	t.Run("ask", func(t *testing.T) { b.ask(t, pressEnter) })
}

func (r *rig) registerCodex() {
	r.toml(".codex/config.toml", r.markServer()["command"], "mcp_servers", "my-marks", "command")
	r.toml(".codex/config.toml", r.markServer()["args"], "mcp_servers", "my-marks", "args")
}

func TestAntigravityACPTool(t *testing.T) {
	b := agyBench(session.AntigravityACP)
	b.start = func(r *rig, _ []string) {
		r.registerJSON(".gemini/config/mcp_config.json")
		worker(r, session.AntigravityACP, agyACP(r))("next_action", "user", "OPEN-0")
	}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	t.Run("assignment", b.assignment)
	t.Run("ask", func(t *testing.T) { b.ask(t, nil) })
}

func TestAntigravityInteractiveTool(t *testing.T) {
	b := agyBench(session.AntigravityCLI)
	b.start = func(r *rig, _ []string) {
		r.registerJSON(".gemini/config/mcp_config.json")
		r.terminal("agy", "--no-server", "-i", "OPEN-0")
	}
	t.Run("builtins", b.builtins)
	t.Run("identity", b.identity)
	t.Run("exposure", b.exposure)
	t.Run("permission", b.permission)
	b.rig = agyRigAllowing
	t.Run("ask", func(t *testing.T) { b.ask(t, pressEnter) })
}

// registerJSON adds the connection beside the filters a plan put in the entry.
func (r *rig) registerJSON(name string) {
	for key, value := range r.markServer() {
		r.merge(name, value, "mcpServers", "my-marks", key)
	}
}

func agyBench(surface session.Surface) workbench {
	return workbench{surface: surface, rig: agyRig, asking: agyRigAsking, shell: agyTool, look: agyTool("sleep 3"), absent: []string{"web_fetch"},
		mark: func(tool string) reply {
			return reply{Tool: "call_mcp_tool", Args: map[string]any{"ServerName": "my-marks", "ToolName": tool, "Arguments": map[string]any{}}}
		}}
}
