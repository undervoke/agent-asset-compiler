package tool

import (
	"slices"

	"github.com/undervoke/agent-protocol-kit/session"
)

// Decide returns the strictest rule that covers a call: Deny before Ask before
// Allow. A call that could be one of several targets, or a line of several
// commands, is refused or asked about if any part matches, but allowed only if
// every part does. Servers only have to describe those whose As differs from
// the name a rule uses.
func Decide(surface session.Surface, rules []Rule, call Call, servers []Server) (Rule, bool) {
	described, registered := native(servers, rules)
	parts, plain := split(identify(surface.Harness(), call, described, registered))
	covering := func(effect Effect, part Target) int {
		return slices.IndexFunc(registered, func(r Rule) bool {
			return r.Effect == effect && r.covers(part) && (effect != Allow || plain || r.Command == "")
		})
	}
	for _, effect := range []Effect{Deny, Ask} {
		for _, part := range parts {
			if i := covering(effect, part); i >= 0 {
				return rules[i], true
			}
		}
	}
	if len(parts) == 0 || slices.ContainsFunc(parts, func(part Target) bool { return covering(Allow, part) < 0 }) {
		return Rule{}, false
	}
	return rules[covering(Allow, parts[0])], true
}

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
