// Package hook lets one command answer the lifecycle events of every harness.
// Bind registers the command, and Serve translates each native event for it
// and its reply back.
package hook

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// Name is a lifecycle event.
type Name string

const (
	BeforeTool   Name = "before_tool"
	AfterTool    Name = "after_tool"
	SessionStart Name = "session_start"
	Stop         Name = "stop"
)

// Event is what a hook observes.
type Event struct {
	Name Name `json:"event"`
	session.Identity
	// CWD is where the session works, or where a shell call starts. It is empty
	// on Hermes Agent, which does not tell.
	CWD string `json:"cwd,omitempty"`

	// Tool is set for BeforeTool and AfterTool.
	Tool *Tool `json:"tool,omitempty"`
	// Permission marks a BeforeTool that answers the harness's own permission
	// request, after the call passed an earlier BeforeTool.
	Permission bool `json:"permission,omitempty"`
	// Result is the tool's output as the harness reports it.
	Result json.RawMessage `json:"result,omitempty"`
	Failed bool            `json:"failed,omitempty"`

	// Resumed is nil where the surface cannot tell a resumed session.
	Resumed *bool `json:"resumed,omitempty"`
	// Continued marks a Stop that follows an earlier continuation, so a hook
	// can avoid continuing forever.
	Continued bool `json:"continued,omitempty"`
}

type Tool struct {
	tool.Call        // tool.Identify tells what it targets
	ID        string `json:"id,omitempty"`
}

// Decision answers a BeforeTool.
type Decision string

const (
	// Pass does not stop the call; the harness still applies its permissions.
	Pass Decision = ""
	Deny Decision = "deny"
	// Ask requests a permission decision even where the harness would not.
	Ask Decision = "ask"
	// Approve also grants the permission the harness would ask for. On OpenCode
	// and Codex Desktop that includes what the user's own rules ask about.
	Approve Decision = "approve"
)

// Reply is what a hook answers. The zero Reply changes nothing.
type Reply struct {
	Decision Decision `json:"decision,omitempty"`
	Reason   string   `json:"reason,omitempty"` // shown to the agent with a denial, or with a request
	// Context is added after a tool's result, or at the start of a session.
	Context string `json:"context,omitempty"`
	// Continue keeps a stopping turn running with this input.
	Continue string `json:"continue,omitempty"`
}

// UnsupportedError reports a reply or registration the surface cannot honor.
type UnsupportedError struct {
	Surface  session.Surface
	Protocol Name
	Feature  string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("%s does not support %s of %s", e.Surface, e.Feature, e.Protocol)
}

//go:embed bindings.tsv
var bindingsTable string

type binding struct{ contract, harness, kind, key, value string }

var bindings = func() (list []binding) {
	for _, r := range host.Rows(bindingsTable) {
		list = append(list, binding{r[0], r[1], r[2], r[3], r[4]})
	}
	return list
}()

// check returns an error unless the reply asks only for what the surface does.
func (r Reply) check(surface session.Surface, supports session.Capabilities, event Name) error {
	asks := map[string]bool{"deny": r.Decision == Deny, "ask": r.Decision == Ask, "approve": r.Decision == Approve, "context": r.Context != "", "continue": r.Continue != ""}
	for _, feature := range []string{"deny", "ask", "approve", "context", "continue"} {
		if asks[feature] && !supports.Supports(string(event), feature) {
			return &UnsupportedError{surface, event, feature}
		}
	}
	// A decision such as "block" would otherwise be written as a pass and let
	// the call run. Delete when Decision is no longer a string.
	if r.Decision != Pass && r.Decision != Deny && r.Decision != Ask && r.Decision != Approve {
		return fmt.Errorf("unknown decision %q", r.Decision)
	}
	return nil
}
