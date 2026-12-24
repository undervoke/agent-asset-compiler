package tool

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
)

func (e Effect) refuses() bool { return e == Hide || e == Deny }

// claude denies a bare tool name by removing the tool, and a pattern only when
// a call matches it.
func (p *planner) claude(r Rule) Result {
	worker := p.surface == session.ClaudeStreamJSON
	if r.Effect == Show {
		return p.claudeShown(r, worker)
	}
	if limits := p.widens(r); limits != nil {
		return Result{Limits: limits}
	}
	rule := p.setting(r.Builtin)
	switch {
	case r.Server != "":
		rule = p.calls(r.Target)[0]
	case r.Command != "":
		rule += "(" + r.Command + ")"
	}
	list := map[Effect]string{Hide: "deny", Deny: "deny", Ask: "ask", Allow: "allow"}[r.Effect]
	result := Result{Mechanism: "permissions." + list, Hidden: r.Effect.refuses() && r.Command == "", Blocked: r.Effect.refuses()}
	option := map[string]string{"deny": "--disallowedTools", "allow": "--allowedTools"}[list]
	if worker && option != "" {
		result.Mechanism = option
		p.flag(option, rule)
	} else {
		p.set("settings", []string{rule}, "permissions", list)
		result.Needs = []string{"the session reads the settings file"}
	}
	if r.Effect == Allow {
		result.Limits = []string{"a deny or ask rule from another source still applies"}
	}
	return result
}

func (p *planner) claudeShown(r Rule, worker bool) Result {
	switch {
	case r.Server != "":
		return p.shownByInventory(r)
	case worker:
		return Result{Mechanism: "--tools", Limits: []string{"MCP tools load up front unless ToolSearch is listed too"}}
	case r.Builtin == "grep" || r.Builtin == "glob":
		return Result{Limits: []string{"recent versions offer it only to a worker that lists it in --tools"}}
	}
	return shownByHiding()
}

// shownByHiding reports a shown built-in whose siblings are hidden one by one.
func shownByHiding() Result {
	return Result{Mechanism: "the other common built-ins are hidden", Limits: []string{otherBuiltins}}
}

const otherBuiltins = "built-ins without a common name stay visible"

// shownByInventory reports a shown MCP tool whose siblings are hidden one by one.
func (p *planner) shownByInventory(r Rule) Result {
	if len(inventory(p.servers, r.Server)) == 0 {
		return Result{Limits: []string{fmt.Sprintf("%s hides MCP tools one by one, which needs Server.Tools", p.surface)}}
	}
	return Result{Mechanism: "the server's other tools are hidden", Limits: []string{"tools the server adds later stay visible"}}
}

type object = map[string]any

func (p *planner) openCode(r Rule) Result {
	if r.Effect == Show {
		if r.Server != "" {
			return p.shownByInventory(r)
		}
		return shownByHiding()
	}
	if limits := p.widens(r); limits != nil {
		return Result{Limits: limits}
	}
	action, resource := p.setting(r.Builtin), cmp.Or(r.Command, "*")
	if r.Server != "" {
		action = p.calls(r.Target)[0]
	}
	effect := string(r.Effect)
	if r.Effect.refuses() {
		effect = "deny"
	}
	p.set("settings", []any{object{"action": action, "resource": resource, "effect": effect}}, "permissions")
	result := Result{Mechanism: "permissions", Hidden: r.Effect.refuses() && r.Command == "", Blocked: r.Effect.refuses(),
		Limits: []string{"the last matching rule wins, so a later one in the user's or an agent's list overrides it"}}
	if r.Effect == Deny {
		// A policy only refuses the call, but no permission rule loosens it.
		p.set("settings", []any{object{"action": "tool.use", "resource": action + ":" + resource, "effect": "deny"}}, "policies")
		result.Mechanism = "permissions and policies"
		result.Limits = []string{"a later permission rule can make the tool visible again, but not callable"}
	}
	if strings.Contains(r.Command, "?") {
		result.Limits = append(result.Limits, "? in the pattern matches any one character")
	}
	return result
}

func (p *planner) codex(r Rule) Result {
	if r.Server != "" {
		return p.codexServer(r)
	}
	setting := p.setting(r.Builtin)
	words, isPrefix := prefix(r.Command)
	switch {
	case r.Effect == Show:
		return shownByHiding()
	case r.Command != "" && !isPrefix:
		return Result{Limits: []string{"Codex Desktop rules match whole leading words only"}}
	case r.Command != "":
		quoted, _ := json.Marshal(words)
		reason, _ := json.Marshal(r.Reason)
		fmt.Fprintf(&p.policy, "prefix_rule(pattern = %s, decision = %q", quoted, map[Effect]string{Allow: "allow", Ask: "prompt", Deny: "forbidden"}[r.Effect])
		if r.Reason != "" {
			fmt.Fprintf(&p.policy, ", justification = %s", reason)
		}
		p.policy.WriteString(")\n")
		result := Result{Mechanism: "prefix_rule", Blocked: r.Effect == Deny, Needs: []string{"a new session, which reads the rules"},
			Limits: []string{"a line with redirections, substitutions or variables is matched as one bash call, which the rule misses"}}
		switch r.Effect {
		case Allow:
			result.Limits = append(result.Limits, "the command also runs outside the sandbox")
		case Ask:
			result.Limits = append(result.Limits, "an approved command still runs inside the sandbox, which can stop it or ask again")
		}
		return result
	case !r.Effect.refuses() || setting == "":
		return Result{}
	case r.Builtin == "web_search":
		p.set("settings", "disabled", setting)
	default:
		p.set("settings", false, strings.Split(setting, ".")...)
	}
	return Result{Mechanism: setting, Hidden: true, Blocked: true}
}

// modes are the approval modes of Codex for MCP tools.
var modes = map[Effect]string{Allow: "approve", Ask: "prompt"}

func (p *planner) codexServer(r Rule) Result {
	entry := []string{"mcp_servers", r.Server}
	// Without a connection Codex rejects the entry and with it the whole config.
	result := Result{Needs: []string{"the server's connection in the same entry; without it Codex Desktop cannot read its config"}}
	set := func(value any, key ...string) {
		p.set("settings", value, append(slices.Clone(entry), key...)...)
		result.Mechanism = key[len(key)-1]
	}
	switch {
	case r.Effect == Show:
		set([]string{r.Tool}, "enabled_tools")
	case r.Effect.refuses() && r.Tool == "":
		set(false, "enabled")
		result.Hidden, result.Blocked = true, true
	case r.Effect.refuses():
		set([]string{r.Tool}, "disabled_tools")
		result.Hidden, result.Blocked = true, true
	case r.Tool == "":
		set(modes[r.Effect], "default_tools_approval_mode")
	case r.Effect == Allow && slices.ContainsFunc(p.rules, func(o Rule) bool { return o.Effect == Ask && o.covers(r.Target) }):
		// Codex would let the mode of a tool win over that of its server.
		return Result{Mechanism: "default_tools_approval_mode", Limits: []string{"a rule that asks about the whole server wins, so the call still asks"}}
	default:
		set(modes[r.Effect], "tools", r.Tool, "approval_mode")
	}
	return result
}

// pi only selects tools. It has no permissions, so nothing asks before a call.
func (p *planner) pi(r Rule) Result {
	if r.Effect == Allow {
		return Result{Mechanism: "Pi runs every call without asking"}
	}
	if r.Effect == Deny || r.Effect == Ask {
		return Result{}
	}
	worker, hide := p.surface == session.PiRPC, r.Effect == Hide
	if r.Server == "" {
		return p.piBuiltin(r, worker, hide)
	}
	if hide && worker {
		if limits := p.widens(r); limits != nil {
			return Result{Limits: limits}
		}
		for _, name := range p.calls(r.Target) {
			p.flag("--exclude-tools", name)
		}
		return Result{Mechanism: "--exclude-tools", Hidden: true, Blocked: true}
	}
	entry := []string{"mcpServers", r.Server}
	result := Result{Mechanism: "toolExposure", Hidden: hide, Blocked: hide, Needs: []string{"the server's connection in the same entry or, for a project file, in the user's"}}
	switch {
	case hide && r.Tool == "":
		result.Mechanism = "exposure"
		p.set("mcp", "hidden", append(entry, "exposure")...)
	case hide:
		p.set("mcp", "hidden", append(entry, "toolExposure", r.Tool)...)
	default:
		p.set("mcp", "hidden", append(slices.Clone(entry), "toolExposure", "*")...)
		p.set("mcp", "codemode", append(slices.Clone(entry), "toolExposure", r.Tool)...)
		result.Limits = []string{"the tool is reached through codemode, whatever exposure its server has, unless Reach names another path"}
	}
	return result
}

func (p *planner) piBuiltin(r Rule, worker, hide bool) Result {
	change := "-" + p.setting(r.Builtin)
	result := Result{Mechanism: "defaultTools", Hidden: hide, Blocked: hide}
	if !hide {
		change = "+" + p.setting(r.Builtin)
		result.Limits = []string{otherBuiltins}
	}
	if worker {
		p.flag("--tools", change)
		result.Mechanism = "--tools"
	} else {
		p.set("settings", []string{change}, "defaultTools")
	}
	return result
}

// antigravity keeps built-ins visible whatever its rules say.
func (p *planner) antigravity(r Rule) Result {
	if r.Effect == Hide || r.Effect == Show {
		return p.antigravityExposure(r)
	}
	rule := ""
	words, isPrefix := prefix(r.Command)
	switch setting := p.setting(r.Builtin); {
	case r.Server != "":
		rule = "mcp(" + r.Server + "/" + cmp.Or(r.Tool, "*") + ")"
	case r.Command != "" && !isPrefix:
		return Result{Limits: []string{"Antigravity rules match whole leading words only"}}
	case r.Command != "":
		rule = "command(" + strings.Join(words, " ") + ")"
	case setting == "":
		return Result{}
	default:
		if limits := p.widens(r); limits != nil {
			return Result{Limits: limits}
		}
		rule = setting + "(*)"
	}
	p.set("settings", []string{rule}, "permissions", string(r.Effect))
	result := Result{Mechanism: "permissions." + string(r.Effect), Blocked: r.Effect == Deny}
	if r.Effect == Allow && r.Builtin == "write" {
		result.Limits = []string{"it allows reading every file too"}
	}
	return result
}

func (p *planner) antigravityExposure(r Rule) Result {
	key := map[Effect]string{Hide: "disabledTools", Show: "enabledTools"}[r.Effect]
	result := Result{Mechanism: key, Hidden: r.Effect == Hide, Blocked: r.Effect == Hide,
		Needs: []string{"the server's connection in the same entry; servers an ACP client passes to session/new do not read it"}}
	switch {
	case r.Server == "":
		return Result{}
	case r.Tool == "":
		p.set("mcp", true, "mcpServers", r.Server, "disabled")
		result.Mechanism = "disabled"
	default:
		p.set("mcp", []string{r.Tool}, "mcpServers", r.Server, key)
	}
	return result
}

func (p *planner) cursor(r Rule) Result {
	setting := p.setting(r.Builtin)
	switch {
	case r.Server != "" && (r.Effect == Hide || r.Effect == Show):
		return Result{Limits: []string{"the SDK has no filter for MCP tools; pass the shown ones as customTools instead of the server"}}
	case r.Server != "" || !r.Effect.refuses() && r.Effect != Show || r.Command != "":
		return Result{}
	case r.Effect == Show:
		result := Result{Mechanism: "tools", Limits: []string{"subagents keep their own tools"}}
		for _, other := range p.shares(r) {
			result.Limits = append(result.Limits, fmt.Sprintf("%s stays visible with it: both are the %s tool", other, setting))
		}
		return result
	}
	if limits := p.widens(r); limits != nil {
		return Result{Limits: limits}
	}
	p.set("agent_options", []string{setting}, "disallowedTools")
	return Result{Mechanism: "disallowedTools", Hidden: true, Blocked: true, Limits: []string{"subagents keep their own tools"}}
}

// grok writes permission rules, which leave a refused tool visible.
func (p *planner) grok(r Rule) Result {
	if r.Effect == Hide || r.Effect == Show {
		return p.grokExposure(r)
	}
	if limits := p.widens(r); limits != nil {
		return Result{Limits: limits}
	}
	setting := p.setting(r.Builtin)
	rules := []string{cmp.Or(setting, "*")}
	switch {
	case r.Server != "":
		rules = []string{"MCPTool(" + p.calls(r.Target)[0] + ")"}
	case r.Command != "":
		if rules = grokCommands(r.Command); rules == nil {
			return Result{Limits: []string{"Grok Build has no exact pattern for this command"}}
		}
	}
	result := Result{Mechanism: "permission." + string(r.Effect), Blocked: r.Effect == Deny, Needs: []string{"a new session, which reads the rules"}}
	option := map[Effect]string{Allow: "--allow", Deny: "--deny"}[r.Effect]
	// An option cuts its value at every comma.
	if p.surface == session.GrokACP && option != "" && !strings.Contains(r.Command, ",") {
		for _, rule := range rules {
			p.flag(option, rule)
		}
		result.Mechanism, result.Needs = option, []string{"the option stands before agent stdio"}
	} else {
		p.set("settings", rules, "permission", string(r.Effect))
	}
	switch {
	case r.Effect == Allow:
		result.Limits = []string{"a deny or ask rule from another source still applies"}
		if r.Builtin == "shell" || r.Builtin == Rest {
			result.Limits = append(result.Limits, "Grok Build still asks about a line that it cannot check whole")
		}
	case r.Effect == Ask && setting == "Grep":
		result.Limits = []string{"a search outside the folders of the session finds nothing, without asking"}
	case r.Command == "":
		result.Limits = slices.Clone(grokLimits[setting])
	}
	return result
}

// grokLimits tell what a rule that denies or asks about a tool does to others.
var grokLimits = map[string][]string{
	"Read":      {"it covers shell commands that read a file too"},
	"Edit":      {"it covers shell commands that write a file too", "it may miss the Delete tool, which a rule for the command rm covers"},
	"Task":      {"it may miss a subagent that a program given to Execute starts"},
	"WebSearch": {"it may miss a search that runs on the servers of xAI"},
}

// grokCommands returns the rules for a Target.Command, or nil when none is
// exact. Grok Build also takes a pattern for the beginning of a command, unless
// it has a class.
func grokCommands(command string) []string {
	if strings.ContainsAny(command, `'"\$`) {
		return nil // it compares commands without their quotes, and fills in variables of a rule
	}
	pattern := strings.NewReplacer("?", "[?]", "[", "[[]", "]", "[]]", ")", `\)`).Replace(command)
	if program, ok := strings.CutSuffix(command, " *"); ok && !strings.Contains(program, "*") {
		bare := grokCommands(program)
		if bare == nil {
			return nil
		}
		return append(bare, "Bash("+pattern+")")
	}
	if head, ok := strings.CutSuffix(pattern, ":*"); ok {
		pattern = head + "[:]*" // :* would stand for any end
	}
	if !strings.Contains(pattern, "[") {
		last := letter.FindStringIndex(pattern)
		if last == nil {
			return nil
		}
		pattern = pattern[:last[0]] + "[" + pattern[last[0]:last[0]+1] + "]" + pattern[last[0]+1:]
	}
	return []string{"Bash(" + pattern + ")"}
}

// letter finds the last letter or digit.
var letter = regexp.MustCompile(`[A-Za-z0-9][^A-Za-z0-9]*$`)

// grokKeys turn a built-in off.
var grokKeys = map[string]struct {
	key []string
	off bool
}{
	"web_search": {[]string{"disable_web_search"}, true},
	"web_fetch":  {[]string{"features", "web_fetch"}, false},
	"subagent":   {[]string{"subagents", "enabled"}, false},
}

func (p *planner) grokExposure(r Rule) Result {
	result := Result{Hidden: true, Blocked: true, Needs: []string{"the user's config.toml, because Grok Build reads this key in no other"}}
	switch key, found := grokKeys[r.Builtin]; {
	case r.Server == "" && (r.Effect == Show || !found):
		return Result{}
	case r.Effect == Show:
		return p.shownByInventory(r)
	case found:
		p.set("settings", key.off, key.key...)
		result.Mechanism = strings.Join(key.key, ".")
	case r.Tool == "":
		p.set("settings", false, "mcp_servers", r.Server, "enabled")
		result.Mechanism, result.Needs = "enabled", []string{"the server's connection in the same entry"}
	default:
		p.set("settings", []string{r.Tool}, "disabled_mcp_tools", r.Server)
		result.Mechanism = "disabled_mcp_tools"
	}
	return result
}
