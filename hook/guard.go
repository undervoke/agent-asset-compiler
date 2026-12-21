package hook

import (
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// Guard answers BeforeTool from permission rules, such as those tool.Permit
// leaves in Plan.Guard, which need no servers. A call no rule covers passes.
func Guard(surface session.Surface, rules []tool.Rule, servers []tool.Server) func(Event) (Reply, error) {
	supports, err := surface.Capabilities("")
	decisions := map[tool.Effect]Decision{tool.Allow: Approve, tool.Ask: Ask, tool.Deny: Deny}
	return func(event Event) (Reply, error) {
		if err != nil || event.Name != BeforeTool {
			return Reply{}, err
		}
		rule, found := tool.Decide(surface, rules, event.Tool.Call, servers)
		// Where a hook cannot ask, tool.Permit put the rule in the harness,
		// which asks once the call passes here.
		if !found || rule.Effect == tool.Ask && !supports.Supports(string(BeforeTool), "ask") {
			return Reply{}, nil
		}
		return Reply{Decision: decisions[rule.Effect], Reason: rule.Reason}, nil
	}
}
