package tool

import (
	_ "embed"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// Effect is what a caller wants for a target. Hide and Show decide what the
// model can discover, and the others what happens to a call.
type Effect string

const (
	Show Effect = "show"
	Hide Effect = "hide"

	// Allow runs a call without asking for permission.
	Allow Effect = "allow"
	// Ask requests a permission decision for a call.
	Ask Effect = "ask"
	// Deny refuses a call. It wins over Ask, and Ask over Allow.
	Deny Effect = "deny"
)

type Rule struct {
	Target
	Effect Effect `json:"effect"`
	Reason string `json:"reason,omitempty"` // shown to the agent with a denial where the harness can
}

// Exposure is what the model may discover. Showing narrows only the group it
// names: shown built-ins hide the other built-ins, and shown tools of a server
// hide its other tools. A Show that cannot be honored hides nothing. What
// neither list names stays as it is.
type Exposure struct {
	Show []Target `json:"show,omitempty"`
	Hide []Target `json:"hide,omitempty"`
}

// Setting is a value for a file or object the caller owns. A list adds to the
// list already there, and any other value replaces it.
type Setting struct {
	// File is "settings", "mcp" or "rules", which Resolve locates, or
	// "agent_options" for the options object of the Cursor SDK.
	File  string   `json:"file"`
	Key   []string `json:"key,omitempty"` // empty means the whole file
	Value any      `json:"value"`
}

//go:embed bindings.tsv
var bindingsTable string

// Roots are locations the caller read from its install machine.
type Roots = host.Roots

// Resolve returns the path of a Setting.File for a scope, "user" or "project".
// The name is that of a rules file.
func Resolve(surface session.Surface, scope, file, name string, roots Roots) (string, error) {
	return host.Locate(host.Rows(bindingsTable), scope+"_"+file, surface.Harness(), name, roots)
}

// Plan is how a surface can honor the requests.
type Plan struct {
	Settings []Setting `json:"settings,omitempty"`
	Args     []string  `json:"args,omitempty"` // options to launch a worker with
	// Guard is what only a BeforeTool hook can do: bind one that answers with
	// hook.Guard and these rules. They name servers as registered, so it needs
	// no description of the servers.
	Guard   []Rule   `json:"guard,omitempty"`
	Results []Result `json:"results"`
}

// Result reports one request.
type Result struct {
	Rule
	// Mechanism is what makes the harness honor the request. Empty means
	// nothing does, and Limits tells why.
	Mechanism string `json:"mechanism,omitempty"`
	// Hidden and Blocked are the two effects a harness may join: whether the
	// model cannot discover the target, and whether a call to it is refused.
	Hidden  bool     `json:"hidden"`
	Blocked bool     `json:"blocked"`
	Needs   []string `json:"needs,omitempty"`  // conditions the caller has to meet
	Limits  []string `json:"limits,omitempty"` // what stays without guarantee
}

type planner struct {
	Plan
	surface  session.Surface
	harness  string
	supports session.Capabilities
	servers  []Server // under registered names, as in rules
	rules    []Rule
	flags    []string // order of lists
	lists    map[string][]string
	policy   strings.Builder // Codex command rules
}

func newPlanner(surface session.Surface, rules []Rule, servers []Server) (*planner, error) {
	supports, err := surface.Capabilities("")
	if err != nil {
		return nil, err
	}
	// A misspelled built-in would otherwise become a rule that matches nothing,
	// reported as blocked. Delete when Builtin is no longer a string.
	for _, r := range rules {
		known := slices.ContainsFunc(names, func(n name) bool { return n.builtin == r.Builtin })
		if (r.Server == "") != known || r.Command != "" && r.Builtin != "shell" {
			return nil, fmt.Errorf("%+v names neither a common built-in tool nor an MCP server", r.Target)
		}
	}
	servers, rules = native(servers, rules)
	return &planner{surface: surface, harness: surface.Harness(), supports: supports, servers: servers, rules: rules, lists: map[string][]string{}}, nil
}

// encoders write a request in the native form of a harness. They leave
// Mechanism empty when it has none with the requested scope.
var encoders = map[string]func(*planner, Rule) Result{
	"claude-code": (*planner).claude,
	"opencode":    (*planner).openCode,
	"codex":       (*planner).codex,
	"pi":          (*planner).pi,
	"antigravity": (*planner).antigravity,
	"cursor":      (*planner).cursor,
}

// Expose converts what the model may discover.
func Expose(surface session.Surface, exposure Exposure, servers []Server) (Plan, error) {
	var rules []Rule
	for _, t := range exposure.Show {
		rules = append(rules, Rule{Target: t, Effect: Show})
	}
	for _, t := range exposure.Hide {
		rules = append(rules, Rule{Target: t, Effect: Hide})
	}
	p, err := newPlanner(surface, rules, servers)
	if err != nil {
		return Plan{}, err
	}
	narrowed := map[string]bool{} // groups, by server or "" for built-ins
	for i, r := range p.rules[:len(exposure.Show)] {
		result := p.expose(r)
		p.add(rules[i], result)
		if result.Mechanism != "" && result.Mechanism != visible {
			narrowed[r.Server] = true
		}
	}
	for _, server := range slices.Sorted(maps.Keys(narrowed)) {
		for _, r := range p.narrow(server) {
			p.rules = append(p.rules, r)
			r.Server = common(servers, server)
			rules = append(rules, r)
		}
	}
	for i, r := range p.rules[len(exposure.Show):] {
		p.add(rules[len(exposure.Show)+i], p.expose(r))
	}
	return p.finish(), nil
}

// visible is the mechanism for a server shown as a whole, which hides nothing.
const visible = "visible unless hidden"

// expose answers one request. A Show without a Mechanism is not honored, so it
// must not narrow its group either.
func (p *planner) expose(r Rule) Result {
	var limit string
	switch {
	case r.Command != "":
		limit = "only a whole tool can be hidden or shown"
	case r.Server == "" && len(p.calls(r.Target)) == 0:
		limit = fmt.Sprintf("%s has no %s tool", p.surface, r.Builtin)
	case r.Effect == Show && p.requests(Hide, r.Target):
		limit = "the same request hides it"
	case r.Effect == Show && r.Server != "" && p.requests(Show, Target{Server: r.Server}):
		return Result{Mechanism: visible}
	default:
		result := encoders[p.harness](p, r)
		if result.Mechanism != "" || len(result.Limits) > 0 {
			return result
		}
		limit = fmt.Sprintf("%s has no setting that would %s only this tool", p.surface, r.Effect)
	}
	return Result{Limits: []string{limit}}
}

// requests reports whether a rule has the effect on the whole target.
func (p *planner) requests(effect Effect, target Target) bool {
	return slices.ContainsFunc(p.rules, func(r Rule) bool { return r.Effect == effect && r.Command == "" && r.covers(target) })
}

// showLists are the surfaces that take a list of the built-ins to show, which
// hides the rest.
var showLists = map[session.Surface]func(p *planner, setting string){
	session.ClaudeStreamJSON: func(p *planner, setting string) { p.flag("--tools", setting) },
	session.CursorSDK:        func(p *planner, setting string) { p.set("agent_options", []string{setting}, "tools") },
}

// narrow leaves a group with the tools the request names, and returns those to
// hide for it. A tool named by a Show that cannot be honored stays as it is.
func (p *planner) narrow(server string) (hide []Rule) {
	if server != "" && slices.Contains([]string{"codex", "pi", "antigravity"}, p.harness) {
		return nil // the setting that shows a tool hides the rest of its server
	}
	named := func(t Target) bool {
		return slices.ContainsFunc(p.rules, func(r Rule) bool {
			return r.Effect == Show && r.Builtin == t.Builtin && r.Server == t.Server && r.Tool == t.Tool
		})
	}
	list := showLists[p.surface]
	for _, t := range p.group(server) {
		switch {
		case server == "" && list != nil:
			if named(t) {
				list(p, p.setting(t.Builtin))
			}
		case !named(t) && !p.requests(Hide, t):
			hide = append(hide, Rule{Target: t, Effect: Hide})
		}
	}
	return hide
}

// group returns the known tools of a server, or the built-ins of the harness.
func (p *planner) group(server string) (group []Target) {
	if server != "" {
		return p.tools(Target{Server: server})
	}
	for _, n := range names {
		if t := (Target{Builtin: n.builtin}); n.harness == p.harness && !slices.Contains(group, t) {
			group = append(group, t)
		}
	}
	return group
}

// tools splits a target into the tools it is known to have.
func (p *planner) tools(t Target) []Target {
	if t.Server == "" || t.Tool != "" {
		return []Target{t}
	}
	var list []Target
	for _, tool := range inventory(p.servers, t.Server) {
		list = append(list, Target{Server: t.Server, Tool: tool})
	}
	return list
}

// calls returns the names of the calls to a target. One that ends in * stands
// for every tool of a server.
func (p *planner) calls(t Target) (list []string) {
	style := mcpStyles[p.harness]
	switch {
	case t.Server == "":
		return Names(p.surface, t, nil)
	case t.Tool == "" && style.join != "":
		return []string{style.cut(style.head(t.Server)) + "*"}
	}
	for _, t := range p.tools(t) {
		list = append(list, style.names(t.Server, t.Tool)...)
	}
	return list
}

// Permit converts what happens to calls. Rules the harness cannot express
// itself go to Plan.Guard where a hook can apply them.
func Permit(surface session.Surface, rules []Rule, servers []Server) (Plan, error) {
	p, err := newPlanner(surface, rules, servers)
	if err != nil {
		return Plan{}, err
	}
	// OpenCode applies the last rule that matches, so the strictest come last.
	order := []Effect{Allow, Ask, Deny}
	// An effect such as "block" would otherwise drop the rule and let the call
	// run. Delete when Effect is no longer a string.
	for _, r := range rules {
		if !slices.Contains(order, r.Effect) {
			return Plan{}, fmt.Errorf("%s: %q is not a permission", r.Target, r.Effect)
		}
	}
	for _, effect := range order {
		for i, r := range p.rules {
			if r.Effect != effect {
				continue
			}
			result := encoders[p.harness](p, r)
			if result.Mechanism == "" {
				result = p.guard(r, result)
			}
			p.add(rules[i], result)
		}
	}
	if slices.ContainsFunc(p.Guard, func(r Rule) bool { return r.Effect == Allow }) {
		// The hook's approval would also answer the prompt of a stricter rule
		// that only the harness holds.
		for _, r := range p.rules {
			if r.Effect == Ask && !slices.Contains(p.Guard, r) {
				p.Guard = append(p.Guard, r)
			}
		}
	}
	return p.finish(), nil
}

// guard leaves a rule to a BeforeTool hook if the surface has one that can
// tell the target from other tools.
func (p *planner) guard(r Rule, native Result) Result {
	if limits := p.unguardable(r); limits != nil {
		limits = slices.DeleteFunc(limits, func(l string) bool { return slices.Contains(native.Limits, l) })
		return Result{Limits: append(native.Limits, limits...)}
	}
	result := Result{Mechanism: "BeforeTool hook", Blocked: r.Effect == Deny, Needs: []string{"a BeforeTool hook that answers with hook.Guard"}}
	if r.Effect == Ask && p.surface == session.AntigravityCLI {
		result.Needs = append(result.Needs, presetAsks)
	}
	if r.Command != "" {
		result.Limits = []string{"commands spelled with inner quotes or variables, or started by another program such as sh -c or xargs, are not seen"}
	}
	if !p.serverless(r) {
		p.Guard = append(p.Guard, r)
		return result
	}
	result.Limits = []string{"a tool of the same name on a server that is not described is covered too"}
	if r.Tool == "" {
		result.Limits = append(result.Limits, "tools the server adds later are not covered")
	}
	for _, t := range p.tools(r.Target) {
		p.Guard = append(p.Guard, Rule{Target: t, Effect: r.Effect, Reason: r.Reason})
	}
	return result
}

// unguardable tells why no hook can apply a rule, or not to its target alone.
func (p *planner) unguardable(r Rule) []string {
	feature := map[Effect]string{Allow: "approve", Ask: "ask", Deny: "deny"}[r.Effect]
	// Codex runs its web search on the model's side, where no hook sees it.
	hosted := p.harness == "codex" && r.Builtin == "web_search"
	switch {
	case r.Server == "" && len(p.calls(r.Target)) == 0:
		return []string{fmt.Sprintf("%s has no %s tool", p.surface, r.Builtin)}
	case !p.supports.Supports("before_tool", feature) || hosted:
		return []string{fmt.Sprintf("neither a setting nor a hook of %s can %s this", p.surface, r.Effect)}
	case p.serverless(r) && !p.described(r.Server):
		return []string{fmt.Sprintf("hooks of %s name an MCP tool without its server, so this needs Server.Tools of every server", p.surface)}
	}
	return p.mistakes(r)
}

// serverless reports whether hooks see the calls a rule is for without their
// server, so that only what every server offers tells whose they are.
func (p *planner) serverless(r Rule) bool {
	return r.Server != "" && mcpStyles[p.harness].join == ""
}

// described reports whether the tools of the server and of every other
// described one are known.
func (p *planner) described(server string) bool {
	return len(inventory(p.servers, server)) > 0 && !slices.ContainsFunc(p.servers, func(s Server) bool { return len(s.Tools) == 0 })
}

func (p *planner) add(r Rule, result Result) {
	result.Rule = r
	p.Results = append(p.Results, result)
}

// set adds a setting, joining lists for the same key.
func (p *planner) set(file string, value any, key ...string) {
	added := reflect.ValueOf(value)
	for i, s := range p.Settings {
		if s.File == file && slices.Equal(s.Key, key) && added.Kind() == reflect.Slice {
			p.Settings[i].Value = reflect.AppendSlice(reflect.ValueOf(s.Value), added).Interface()
			return
		}
	}
	p.Settings = append(p.Settings, Setting{file, key, value})
}

// flag adds to the list a launch option takes.
func (p *planner) flag(option, value string) {
	if p.lists[option] == nil {
		p.flags = append(p.flags, option)
	}
	p.lists[option] = append(p.lists[option], value)
}

func (p *planner) finish() Plan {
	for _, option := range p.flags {
		p.Args = append(p.Args, option, strings.Join(p.lists[option], ","))
	}
	if p.policy.Len() > 0 {
		p.set("rules", p.policy.String())
	}
	return p.Plan
}

// setting returns the harness's own name for a built-in in its settings.
func (p *planner) setting(builtin string) string {
	for _, n := range names {
		if n.harness == p.harness && n.builtin == builtin {
			return n.setting
		}
	}
	return ""
}

// widens reports the tools that the native form of a rule would also cover
// without being requested, so that a rule for one never reaches the others
// unnoticed.
func (p *planner) widens(r Rule) []string {
	if r.Server != "" {
		return p.mistakes(r)
	}
	return unrequested(fmt.Sprintf("the %s setting of %s", p.setting(r.Builtin), p.surface), p.shares(r))
}

// shares returns the other built-ins under the setting of a rule's target that
// the request does not give the same effect.
func (p *planner) shares(r Rule) (others []Target) {
	setting := p.setting(r.Builtin)
	for _, t := range p.group("") {
		if t.Builtin != r.Builtin && setting != "" && p.setting(t.Builtin) == setting && !p.requests(r.Effect, t) {
			others = append(others, t)
		}
	}
	return others
}

// mistakes reports the tools whose calls a hook, or a rule for names, cannot
// tell from those a rule is for, unless the request gives them the same effect.
func (p *planner) mistakes(r Rule) []string {
	if r.Tool != "" && mcpStyles[p.harness].suffix != nil {
		return nil // the suffix keeps the names of tools apart
	}
	known := p.group("")
	for _, s := range p.servers {
		known = append(known, p.group(s.Name)...)
		if len(s.Tools) == 0 {
			known = append(known, Target{Server: s.Name})
		}
	}
	var others []Target
	calls := p.calls(r.Target)
	for _, t := range known {
		own := t.Builtin == r.Builtin && t.Server == r.Server && (r.Tool == "" || t.Tool == "" || t.Tool == r.Tool)
		if !own && !p.requests(r.Effect, t) && overlap(calls, p.calls(t)) {
			others = append(others, t)
		}
	}
	return unrequested(fmt.Sprintf("%s, the name %s gives %s,", strings.Join(calls, " or "), p.surface, r.Target), others)
}

// overlap reports whether two lists of planner.calls share a name.
func overlap(calls, others []string) bool {
	return slices.ContainsFunc(calls, func(call string) bool {
		return slices.ContainsFunc(others, func(other string) bool {
			head, whole := strings.CutSuffix(call, "*")
			otherHead, otherWhole := strings.CutSuffix(other, "*")
			return call == other || whole && strings.HasPrefix(otherHead, head) || otherWhole && strings.HasPrefix(head, otherHead)
		})
	})
}

func unrequested(what string, others []Target) (limits []string) {
	for _, other := range others {
		limits = append(limits, fmt.Sprintf("%s would cover %s too; request both to use it", what, other))
	}
	return limits
}
