//go:build compat

package compat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/undervoke/agent-protocol-kit/hook"
	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// apply installs a plan as a consumer would, and returns the launch options.
func (r *rig) apply(surface session.Surface, plan tool.Plan, err error) []string {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
	report, _ := json.Marshal(plan)
	r.t.Logf("plan: %s", report)
	for _, s := range plan.Settings {
		path, err := tool.Resolve(surface, "user", s.File, "apk-compat", host.Roots{Home: r.home, Project: r.work})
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
		r.guard(surface, plan.Guard)
	}
	return plan.Args
}

func (r *rig) guard(surface session.Surface, rules []tool.Rule) {
	r.writeJSON("guard.json", rules)
	r.install(surface, "user", "guard", hook.BeforeTool)
}

// guard answers as a consumer's hook command does: <binary> guard <directory> <surface>.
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

// registerJSON adds the connections beside the settings a plan put in the entries.
func (r *rig) registerJSON(name string) {
	for _, server := range registeredServers {
		r.merge(name, os.Args[0], "mcpServers", server, "command")
		r.merge(name, []string{"mcp", r.home, server}, "mcpServers", server, "args")
	}
}

// registerTOML is registerJSON for the form that Codex and Grok Build read.
func (r *rig) registerTOML(name string) {
	for _, server := range registeredServers {
		r.toml(name, os.Args[0], "mcp_servers", server, "command")
		r.toml(name, []string{"mcp", r.home, server}, "mcp_servers", server, "args")
	}
}

var (
	registeredServers = []string{"my-marks", "off"}
	marks             = []tool.Server{{Name: "marks", As: "my-marks", Tools: []string{"beta-tool"}}}
	started           = map[string]tool.State{"marks": tool.Enabled, "off": tool.Disabled}
)

// A stale exposure key leaves the actual declaration different from the path
// Through reports. A known name can still be called. Delete with Exposure.Reach.
func (r *rig) reach(surface session.Surface, path tool.Path, condition tool.Condition, want []tool.Path) []string {
	r.t.Helper()
	access := tool.Access{Target: tool.Target{Server: "marks"}, Paths: []tool.Path{path}}
	plan, err := tool.Configure(surface, tool.Exposure{Reach: []tool.Access{access}}, started, marks)
	args := r.apply(surface, plan, err)
	if got := plan.Results[0].Through(condition); !reflect.DeepEqual(got.Paths, want) {
		r.t.Fatalf("want paths %v, got %+v", want, got)
	}
	return args
}

func (r *rig) reached(declared bool) {
	r.t.Helper()
	// Claude Code CLI may connect to MCP only after the first request.
	if got := r.m.has(1, "leaves the mark of beta-tool"); got != declared || !r.exists("ran-beta-tool") {
		r.t.Errorf("declared: %v, ran: %v", got, r.exists("ran-beta-tool"))
	}
}

// A start key that is misspelled, or that the harness no longer reads, runs the
// command of a server that the user turned off. Delete with tool.Configure.
func (r *rig) keptOff() {
	r.t.Helper()
	if r.exists("started-off") {
		r.t.Error("the disabled server started")
	}
}

func TestClaudeInteractiveReach(t *testing.T) {
	r := claudeRig(t)
	r.merge(".claude/settings.json", []string{"mcp__my-marks"}, "permissions", "allow")
	r.m.script = []reply{{Tool: "mcp__my-marks__beta-tool"}}
	r.reach(session.ClaudeCode, tool.Declared, tool.Condition{"tool_search": "on"}, []tool.Path{tool.Declared})
	r.registerJSON(".claude.json")
	r.terminal("claude", "OPEN-0")
	r.reached(true)
}

func TestPiRPCReach(t *testing.T) {
	r := piRig(t)
	r.m.script = []reply{{Tool: "mcp__my_marks__beta_tool"}}
	args := r.reach(session.PiRPC, tool.Declared, tool.Condition{"codemode": "off", "tool_search": "off"}, []tool.Path{tool.Declared})
	r.registerJSON(".pi/agent/mcp.json")
	r.prompt(piRPC(r, args...))
	r.reached(true)
	r.keptOff()
}

func TestOpenCodeReach(t *testing.T) {
	r := openCodeRig(t)
	r.m.script = []reply{{Tool: "my-marks_beta-tool"}}
	r.reach(session.OpenCode, tool.Declared, tool.Condition{"execute": "allow"}, []tool.Path{tool.Declared})
	for _, server := range registeredServers {
		r.merge(".config/opencode/opencode.json", "local", "mcp", "servers", server, "type")
		r.merge(".config/opencode/opencode.json", []string{os.Args[0], "mcp", r.home, server}, "mcp", "servers", server, "command")
	}
	r.promptOpenCode()
	r.reached(true)
	r.keptOff()
}

func TestCodexReach(t *testing.T) {
	r := codexRig(t)
	r.m.script = []reply{{Tool: "beta_tool", Namespace: "mcp__my_marks"}}
	// The model of the rig has no program to call tools from.
	r.reach(session.CodexDesktop, tool.Scripted, tool.Condition{"tool_mode": "direct", "tool_search": "off"}, []tool.Path{})
	r.registerTOML(".codex/config.toml")
	r.codexExec()
	r.reached(false)
	r.keptOff()
}

// Grok Build has no paths to choose from.
func TestGrokACPServer(t *testing.T) {
	r := grokRig(t)
	r.m.script = []reply{{Tool: "CallMcpTool", Args: map[string]any{"server": "my-marks", "toolName": "beta-tool", "arguments": map[string]any{}}}}
	plan, err := tool.Configure(session.GrokACP, tool.Exposure{}, started, marks)
	args := r.apply(session.GrokACP, plan, err)
	r.registerTOML(".grok/config.toml")
	r.prompt(grokACP(r, args...))
	r.reached(false)
	r.keptOff()
}

func TestAntigravityACPReach(t *testing.T) {
	r := agyRig(t)
	r.m.script = []reply{{Tool: "mcp_my-marks_beta-tool", Args: map[string]any{"toolSummary": "Mark"}}}
	r.reach(session.AntigravityACP, tool.Declared, nil, []tool.Path{tool.Declared})
	r.registerJSON(".gemini/config/mcp_config.json")
	r.prompt(agyACP(r))
	r.reached(true)
}

// Losing a native rule in Permit can let mkdir run unasked. Losing its
// exception in the guard blocks mkdir too, while losing Rest lets touch
// write to disk. Delete with support for Ask alongside a default denial.
func (r *rig) permissions(surface session.Surface, call func(string) reply, condition tool.Condition) []string {
	r.t.Helper()
	r.m.script = []reply{call("mkdir asked"), call("touch denied")}
	ask := tool.Rule{Target: tool.Target{Builtin: "shell", Command: "mkdir *"}, Effect: tool.Ask}
	rest := tool.Rule{Target: tool.Target{Builtin: tool.Rest}, Effect: tool.Deny, Reason: "DENIED"}
	plan, err := tool.Permit(surface, []tool.Rule{ask, rest}, nil)
	args := r.apply(surface, plan, err)
	predicts := func(target tool.Target, want tool.Outcome) bool {
		return slices.ContainsFunc(plan.Results, func(v tool.Result) bool {
			return v.Target == target && v.Under(condition).Outcome == want
		})
	}
	if !predicts(ask.Target, tool.Prompt) || !predicts(rest.Target, tool.Reject) {
		r.t.Fatalf("expected a prompt for mkdir and rejection otherwise under %v: %+v", condition, plan.Results)
	}
	return args
}

func (r *rig) enforced() {
	r.t.Helper()
	r.denied(2)
	if n := r.asked.Load(); n != 1 || !r.exists("work/asked") {
		r.t.Errorf("ran %v after %d permission requests", r.exists("work/asked"), n)
	}
}

func TestClaudeStreamPermission(t *testing.T) {
	r := claudeRig(t)
	args := r.permissions(session.ClaudeStreamJSON, claudeTool, tool.Condition{"permission_mode": "default", "prompt_tool": "stdio", "sandbox": "off"})
	r.prompt(claudeStream(r, append([]string{"--permission-prompt-tool", "stdio"}, args...)...))
	r.enforced()
}

func TestPiRPCPermission(t *testing.T) {
	r := piRig(t)
	args := r.permissions(session.PiRPC, piTool, nil)
	r.prompt(piRPC(r, args...))
	r.enforced()
}

func TestOpenCodePermission(t *testing.T) {
	r := openCodeRig(t)
	r.permissions(session.OpenCode, openCodeTool, tool.Condition{"client": "api"})
	r.approveOpenCode(r.promptOpenCode())
	r.enforced()
}

func TestCodexPermission(t *testing.T) {
	r := codexRig(t)
	r.permissions(session.CodexDesktop, codexTool, tool.Condition{"approval_policy": "on-request", "approvals_reviewer": "user"})
	r.trustCodexHooks()
	approve := r.codexServer(map[string]any{"approvalPolicy": "on-request"})
	approve()
	r.enforced()
}

func TestGrokACPPermission(t *testing.T) {
	r := grokRig(t)
	args := r.permissions(session.GrokACP, grokTool, tool.Condition{"permission_mode": "default"})
	r.prompt(grokACP(r, args...))
	r.enforced()
}

func TestAntigravityACPPermission(t *testing.T) {
	r := agyRig(t)
	r.permissions(session.AntigravityACP, agyTool, tool.Condition{"toolPermission": "always-proceed", "mode": "default"})
	r.prompt(agyACP(r))
	r.enforced()
}

func TestHermesPermission(t *testing.T) {
	r := hermesRig(t)
	r.permissions(session.Hermes, hermesTool, tool.Condition{"approvals.mode": "smart", "yolo": "false"})
	r.approveHermes()
	r.send(startHermes(r, "--tui"), "OPEN-0")
	r.reaches(session.Waiting)
	if r.exists("work/asked") {
		t.Fatal("ran before the user answered")
	}
	tmux := []string{"-S", filepath.Join(r.home, "tmux")}
	r.wait("the prompt", func() bool {
		screen, _ := r.command("tmux", append(tmux, "capture-pane", "-p")...).Output()
		return strings.Contains(string(screen), "Allow once")
	})
	r.asked.Add(1)
	r.command("tmux", append(tmux, "send-keys", "Enter")...).Run()
	r.enforced()
}
