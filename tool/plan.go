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

// Effect is what a caller wants for a target. Hide, Show and Reach decide what
// the model can discover, and the others what happens to a call.
type Effect string

const (
	Show  Effect = "show"
	Hide  Effect = "hide"
	Reach Effect = "reach"

	// Allow runs a call without asking for permission.
	Allow Effect = "allow"
	// Ask requests a permission decision for a call.
	Ask Effect = "ask"
	// Deny refuses a call. It wins over Ask, and Ask over Allow.
	Deny Effect = "deny"

	// Allowed and Asked are only in Plan.Guard. They mark what an Allow or Ask
	// covers that the harness decides about, so that a hook leaves it alone.
	Allowed Effect = "allowed"
	Asked   Effect = "asked"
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
	// Reach limits the ways to the tools of a server that stay visible.
	Reach []Access `json:"reach,omitempty"`
}

// Setting is a value for a file or object the caller owns. A list adds to the
// list already there unless Replace is set, and any other value replaces it.
type Setting struct {
	// File is "settings", "mcp" or "rules", which Resolve locates, or
	// "agent_options" for the options object of the Cursor SDK.
	File    string   `json:"file"`
	Key     []string `json:"key,omitempty"` // empty means the whole file
	Value   any      `json:"value"`
	Replace bool     `json:"replace,omitempty"`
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
	// Servers is only in a plan of Configure.
	Servers []ServerPlan `json:"servers,omitempty"`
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
	// Resolutions are what a rule of Permit comes to by how the session is
	// launched, or a stricter one of the request that covers all of its target.
	// Under picks the one for a launch.
	Resolutions []Resolution `json:"resolutions,omitempty"`
	// Reached are the paths that stay open for a Reach by how the session is
	// launched. Through picks those for a launch.
	Reached []Reached `json:"reached,omitempty"`
}

type planner struct {
	Plan
	surface  session.Surface
	harness  string
	supports session.Capabilities
	servers  []Server // under registered names, as in rules
	rules    []Rule
	applied  map[Rule]string // the mechanism of each rule of Permit
	shown    []Target        // tools whose servers show no other
	reaches  []Target        // of every Reach
	opened   []Target        // of the Reaches that are honored
	revives  bool            // a server hidden as a whole can be enabled again
	flags    []string        // order of lists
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
		known := r.Builtin == Rest || slices.ContainsFunc(names, func(n name) bool { return n.builtin == r.Builtin })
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
	"grok":        (*planner).grok,
	"hermes":      func(*planner, Rule) Result { return Result{} }, // hooks only
}

// Expose converts what the model may discover.
func Expose(surface session.Surface, exposure Exposure, servers []Server) (Plan, error) {
	p, err := discover(surface, exposure, servers, false)
	if err != nil {
		return Plan{}, err
	}
	return p.finish(), nil
}

// discover plans an Exposure. With revives, a Reach is planned for a server that
// is hidden as a whole too.
func discover(surface session.Surface, exposure Exposure, servers []Server, revives bool) (*planner, error) {
	var rules []Rule
	for _, t := range exposure.Show {
		rules = append(rules, Rule{Target: t, Effect: Show})
	}
	for _, t := range exposure.Hide {
		rules = append(rules, Rule{Target: t, Effect: Hide})
	}
	p, err := newPlanner(surface, rules, servers)
	if err != nil {
		return nil, err
	}
	p.revives = revives
	narrowed := map[string]bool{} // groups, by server or "" for built-ins
	for i, r := range p.rules[:len(exposure.Show)] {
		result := p.expose(r)
		p.add(rules[i], result)
		if result.Mechanism != "" && result.Mechanism != visible {
			narrowed[r.Server] = true
			p.shown = append(p.shown, r.Target)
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
	p.reachAll(exposure.Reach, servers)
	return p, nil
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
	// What the rest comes to depends on every other rule.
	turn := func(i int) int {
		if p.rules[i].Builtin == Rest {
			return len(order)
		}
		return slices.Index(order, p.rules[i].Effect)
	}
	turns := make([]int, len(p.rules))
	for i := range turns {
		turns[i] = i
	}
	slices.SortStableFunc(turns, func(a, b int) int { return turn(a) - turn(b) })
	p.applied = map[Rule]string{}
	for _, i := range turns {
		result := p.permit(p.rules[i])
		p.applied[p.rules[i]] = result.Mechanism
		p.add(rules[i], result)
	}
	p.inform()
	for n, i := range turns {
		p.Results[n].Resolutions = p.resolutions(p.rules[i])
	}
	return p.finish(), nil
}

// inform tells the hook which calls the harness decides about: beside a rule for
// the rest those that any other covers, and beside an approval, which would
// answer their prompt, those that a rule asks about. The hook refuses what a
// rule denies too, because it sees some calls that the harness takes for others.
func (p *planner) inform() {
	holds := func(is func(Rule) bool) bool { return slices.ContainsFunc(p.Guard, is) }
	rested := holds(func(r Rule) bool { return r.Builtin == Rest })
	approves := holds(func(r Rule) bool { return r.Effect == Allow })
	for _, r := range p.rules {
		if p.applied[r] == hookHeld || !rested && !(approves && r.Effect == Ask) {
			continue
		}
		if r.Effect != Deny {
			r = Rule{Target: r.Target, Effect: map[Effect]Effect{Allow: Allowed, Ask: Asked}[r.Effect]}
		}
		p.leave(r)
	}
}

func (p *planner) permit(r Rule) Result {
	var result Result
	if r.Builtin == Rest {
		result = p.rest(r)
	} else if result = encoders[p.harness](p, r); result.Mechanism == "" {
		result = p.guard(r, result)
	}
	if need := approvals[p.harness]; r.Effect == Allow && result.Mechanism == hookHeld && need != "" {
		result.Needs = append(result.Needs, need)
	}
	if p.harness == "codex" && result.Mechanism != "" {
		result.Limits = append(result.Limits, bundledOnly)
		if r.Effect == Ask {
			result.Limits = append(result.Limits, "Codex Desktop can set another approval policy for a turn")
		}
	}
	return result
}

const bundledOnly = "checked with the bundled CLI, not in Codex Desktop itself"

// approvals tell what has to be so because the approval of a hook would grant
// it too. The other harnesses still ask what a rule of the user asks about.
var approvals = map[string]string{
	"opencode": "no rule from another source, such as the user's settings, asks about these calls, because the hook's approval answers that too",
	"codex":    "no rule from another source, such as the user's settings, asks about these calls and none asks to leave the sandbox, because the hook's approval answers that too",
}

// gatewayLimits tell what a rule for the rest does about the way to other tools.
var gatewayLimits = map[string]string{
	"opencode":    "a program given to execute can send HTTP requests itself, which only a rule for web_fetch covers",
	"pi":          "a program given to codemode can run classifier and image models itself",
	"antigravity": "the model finds an MCP tool that is not declared by reading a file, which only a rule for read allows",
	"grok":        "no hook sees a subagent that a program given to Execute starts, and maybe none a search that runs on the servers of xAI",
}

// rest leaves the calls no other rule covers to a hook. A setting would not do:
// each harness has some default that also changes what a matched rule comes to,
// such as dontAsk of Claude Code, which refuses what a rule asks about.
func (p *planner) rest(r Rule) Result {
	switch {
	case r.Effect != Allow:
	case p.harness == "pi":
		return p.pi(r)
	case p.harness == "grok":
		return p.grok(r)
	case p.harness == "opencode":
		// An approval would also answer what a rule of the user asks about.
		return Result{Mechanism: "OpenCode runs every call that no rule is about",
			Limits: []string{"a deny or ask rule from another source still applies", "OpenCode asks before it reads a .env file"}}
	case p.harness == "codex":
		return Result{Limits: []string{"it takes the approval of a hook, which would also answer what a rule from another source, such as the user's settings, asks about; Codex Desktop does not tell a hook which it is"}}
	}
	if limits := p.unguardable(r); limits != nil {
		return Result{Limits: limits}
	}
	for _, other := range p.rules {
		if limits := p.confused(other); limits != nil {
			return Result{Limits: append([]string{fmt.Sprintf("it would also apply to %s, which a hook cannot tell from the rest", other.Target)}, limits...)}
		}
		if other.Effect == Ask && p.applied[other] == "" && len(p.calls(other.Target)) > 0 {
			return Result{Limits: []string{fmt.Sprintf("it conflicts with the rule that asks about %s, which nothing applies: a hook would refuse or allow those calls instead, or let them run", other.Target)}}
		}
	}
	p.leave(r)
	result := Result{Mechanism: hookHeld, Blocked: r.Effect == Deny, Needs: []string{hookNeeded}}
	if r.Effect != Allow {
		result.Limits = []string{"it covers the harness's own tools without a common name too",
			"an allowed command with a redirection, substitution or assignment counts as one no rule covers"}
		if limit := gatewayLimits[p.harness]; limit != "" {
			result.Limits = append(result.Limits, limit)
		}
	}
	if p.harness == "codex" && r.Effect == Deny {
		result.Limits = append(result.Limits, "no hook sees the web search")
	}
	return result
}

// hookHeld is the mechanism of a rule in Plan.Guard.
const (
	hookHeld   = "BeforeTool hook"
	hookNeeded = "a BeforeTool hook that answers with hook.Guard and that hook.Check reports as ready"
)

// guard leaves a rule to a BeforeTool hook if the surface has one that can
// tell the target from other tools.
func (p *planner) guard(r Rule, native Result) Result {
	if limits := p.unguardable(r); limits != nil {
		limits = slices.DeleteFunc(limits, func(l string) bool { return slices.Contains(native.Limits, l) })
		return Result{Limits: append(native.Limits, limits...)}
	}
	result := Result{Mechanism: hookHeld, Blocked: r.Effect == Deny, Needs: []string{hookNeeded}}
	if r.Command != "" {
		result.Limits = []string{"commands spelled with inner quotes or variables, or started by another program such as sh -c or xargs, are not seen"}
	}
	p.leave(r)
	if !p.serverless(r) {
		return result
	}
	result.Limits = []string{"a tool of the same name on a server that is not described is covered too"}
	if r.Tool == "" {
		result.Limits = append(result.Limits, "tools the server adds later are not covered")
	}
	return result
}

// leave puts a rule in Plan.Guard, by tool where hooks do not see the server.
func (p *planner) leave(r Rule) {
	targets := []Target{r.Target}
	if p.serverless(r) {
		targets = p.tools(r.Target)
	}
	for _, t := range targets {
		if rule := (Rule{Target: t, Effect: r.Effect, Reason: r.Reason}); !slices.Contains(p.Guard, rule) {
			p.Guard = append(p.Guard, rule)
		}
	}
}

// hookFeatures are what a hook has to support to apply an effect.
var hookFeatures = map[Effect]string{Allow: "approve", Ask: "ask", Deny: "deny"}

// unguardable tells why no hook can apply a rule, or not to its target alone.
func (p *planner) unguardable(r Rule) []string {
	// Codex runs its web search on the model's side, where no hook sees it.
	hosted := p.harness == "codex" && r.Builtin == "web_search"
	switch {
	case r.Server == "" && r.Builtin != Rest && len(p.calls(r.Target)) == 0:
		return []string{fmt.Sprintf("%s has no %s tool", p.surface, r.Builtin)}
	case !p.supports.Supports("before_tool", hookFeatures[r.Effect]) || hosted:
		return []string{fmt.Sprintf("neither a setting nor a hook of %s can %s this", p.surface, r.Effect)}
	}
	return p.confused(r)
}

// confused tells why a hook would take other calls for those a rule is for.
func (p *planner) confused(r Rule) []string {
	if p.serverless(r) && !p.described(r.Server) {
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

// set adds a setting. For a key that has one, it joins lists and replaces any
// other value.
func (p *planner) set(file string, value any, key ...string) {
	added := reflect.ValueOf(value)
	for i, s := range p.Settings {
		if s.File != file || !slices.Equal(s.Key, key) {
			continue
		}
		if added.Kind() == reflect.Slice {
			value = reflect.AppendSlice(reflect.ValueOf(s.Value), added).Interface()
		}
		p.Settings[i].Value = value
		return
	}
	// The plan is the caller's to change, and key can be that of a table.
	p.Settings = append(p.Settings, Setting{File: file, Key: slices.Clone(key), Value: value})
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
		// A rule of Grok Build for reading is one for searches too, which run
		// without asking.
		wider := p.harness == "grok" && r.Builtin == "read" && r.Effect != Allow && p.setting(t.Builtin) == p.setting("grep")
		if t.Builtin != r.Builtin && setting != "" && (wider || p.setting(t.Builtin) == setting) && !p.requests(r.Effect, t) {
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
