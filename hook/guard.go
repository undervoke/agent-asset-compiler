package hook

import (
	"errors"

	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// Guard answers BeforeTool from permission rules, such as those tool.Permit
// leaves in Plan.Guard, which need no servers. A call no rule covers passes.
func Guard(surface session.Surface, rules []tool.Rule, servers []tool.Server) func(Event) (Reply, error) {
	supports, err := surface.Capabilities("")
	decisions := map[tool.Effect]Decision{tool.Allow: Approve, tool.Ask: Ask, tool.Deny: Deny}
	features := map[tool.Effect]string{tool.Allow: "approve", tool.Ask: "ask", tool.Deny: "deny"}
	return func(event Event) (Reply, error) {
		if err != nil || event.Name != BeforeTool {
			return Reply{}, err
		}
		// The caller can pass an event that a harness or a program wrote.
		// Delete when Event cannot lack the tool of a BeforeTool.
		if event.Tool == nil {
			return Reply{}, errors.New("the before_tool event names no tool")
		}
		rule, found := tool.Decide(surface, rules, event.Tool.Call, servers)
		// Where a hook cannot ask or approve, tool.Permit put the rule in the
		// harness, which decides once the call passes here.
		if !found || rule.Effect != tool.Deny && !supports.Supports(string(BeforeTool), features[rule.Effect]) {
			return Reply{}, nil
		}
		return Reply{Decision: decisions[rule.Effect], Reason: rule.Reason}, nil
	}
}
