package tool

import (
	"slices"

	"github.com/undervoke/agent-protocol-kit/session"
)

// Decide returns the strictest rule that covers a call: Deny before Ask before
// Allow. A call that could be one of several targets, or a line of several
// commands, is refused or asked about if any part matches, but allowed only if
// every part does. A rule for Rest covers each part that no other rule does,
// except calls through which the harness finds or runs other tools: their own
// calls are decided about one by one. A call that comes to Allowed or Asked
// counts as one no rule covers. Servers only have to describe those whose As
// differs from the name a rule uses.
func Decide(surface session.Surface, rules []Rule, call Call, servers []Server) (Rule, bool) {
	described, registered := native(servers, rules)
	parts, plain := split(identify(surface.Harness(), call, described, registered))
	if len(parts) == 0 {
		parts = []Target{{}} // which only Rest covers
	}
	covering := func(part Target) int {
		return strictest(registered, func(r Rule) bool {
			return r.covers(part) && (plain || r.Command == "" || r.Effect != Allow && r.Effect != Allowed)
		})
	}
	rest := -1
	if !slices.Contains(gateways[surface.Harness()], call.Name) {
		rest = strictest(rules, func(r Rule) bool { return r.Builtin == Rest })
	}
	uncovered := false
	var deciding []Rule
	for _, part := range parts {
		i := covering(part)
		if i < 0 {
			i = rest
		}
		if i < 0 {
			uncovered = true
			continue
		}
		deciding = append(deciding, rules[i])
	}
	i := strictest(deciding, func(Rule) bool { return true })
	if i < 0 || uncovered && deciding[i].Effect == Allow || deciding[i].Effect == Allowed || deciding[i].Effect == Asked {
		return Rule{}, false
	}
	return deciding[i], true
}

// strictness orders the effects of Plan.Guard. What only the hook decides about
// comes before its equal, for a line that has both.
var strictness = []Effect{Deny, Ask, Asked, Allow, Allowed}

// strictest returns the index of the first rule with the strictest effect among
// those that apply, or -1.
func strictest(rules []Rule, applies func(Rule) bool) int {
	for _, effect := range strictness {
		if i := slices.IndexFunc(rules, func(r Rule) bool { return r.Effect == effect && applies(r) }); i >= 0 {
			return i
		}
	}
	return -1
}

// gateways are the tools through which a harness finds or runs others.
// gatewayLimits has what else they do.
var gateways = map[string][]string{"claude-code": {"ToolSearch"}, "opencode": {"execute"}, "pi": {"codemode", "tool_search"},
	"grok": {"Execute", "GetMcpTools"}, "hermes": {"tool_search", "tool_describe"}}

// split replaces a shell line by its commands. plain is false when the line
// may do more than they show.
func split(targets []Target) (parts []Target, plain bool) {
	plain = true
	for _, t := range targets {
		list, simple := commands(t.Command)
		plain = plain && simple
		for _, command := range list {
			parts = append(parts, Target{Builtin: t.Builtin, Command: command})
		}
		if len(list) == 0 {
			parts = append(parts, t)
		}
	}
	return parts, plain
}

func (r Rule) covers(part Target) bool {
	return r.Server == part.Server && r.Builtin == part.Builtin && (r.Tool == "" || r.Tool == part.Tool) &&
		(r.Command == "" || matches(r.Command, part.Command))
}
