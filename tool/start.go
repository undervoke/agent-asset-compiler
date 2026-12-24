package tool

import (
	"fmt"
	"maps"
	"slices"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// State is what the entry of an MCP server says about whether it is on. Only
// Enabled and Disabled can be requested.
type State string

const (
	Enabled  State = "enabled"
	Disabled State = "disabled"
	// Unset means that the entry says neither, which harnesses take for Enabled.
	Unset State = "unset"
	// Unsupported means that the harness reads no such key in that scope.
	Unsupported State = "unsupported"
	// Invalid means that the entry is missing or no object, or its key no boolean.
	Invalid State = "invalid"
)

// ServerPlan is what a plan guarantees about a server as a whole.
type ServerPlan struct {
	Server string `json:"server"`
	Start  State  `json:"start,omitempty"` // as requested
	// Mechanism is the key that Start is written to. Empty means that nothing
	// is written for it, and Limits tells why.
	Mechanism string `json:"mechanism,omitempty"`
	// LaunchPrevented tells that the harness neither launches the server nor
	// connects to it by itself, whether Start or a Hide sees to that.
	LaunchPrevented bool `json:"launch_prevented"`
	// ToolsHidden tells that the model finds none of its tools.
	ToolsHidden bool `json:"tools_hidden"`
	// EnablingUnhides tells that a Hide of the request uses the key that turns
	// the server on, so that whoever enables it undoes the Hide too.
	EnablingUnhides bool     `json:"enabling_unhides"`
	Switch          Switch   `json:"switch"`
	Needs           []string `json:"needs,omitempty"`
	Limits          []string `json:"limits,omitempty"`
}

// Switch is how the user enables a server in the app of the harness.
type Switch struct {
	// Support is native, unsupported, or unknown when nobody has tried it.
	Support string `json:"support"`
	// Scope is where the change goes: "entry" for the entry of the server,
	// where ReadToggle finds it, "project" for a list the harness keeps for one
	// project, or "service" for one directory until its service restarts.
	Scope           string `json:"scope,omitempty"`
	VerifiedVersion string `json:"verified_version,omitempty"`
	Note            string `json:"note,omitempty"`
}

var switchScopes = map[session.Surface]string{
	session.OpenCode:       "service",
	session.Pi:             "entry",
	session.AntigravityCLI: "entry",
	session.ClaudeCode:     "project",
	session.GrokCLI:        "entry",
}

// toggle is the key of a server's entry that turns it off.
type toggle struct {
	file    string
	servers []string // the key of the entries
	key     string
	off     bool // the value that does
	hides   bool // a Hide of the whole server uses it too
}

var toggles = map[string]toggle{
	"opencode":    {"settings", []string{"mcp", "servers"}, "disabled", true, false},
	"codex":       {"settings", []string{"mcp_servers"}, "enabled", false, true},
	"pi":          {"mcp", []string{"mcpServers"}, "enabled", false, false},
	"antigravity": {"mcp", []string{"mcpServers"}, "disabled", true, true},
	"grok":        {"settings", []string{"mcp_servers"}, "enabled", false, true},
}

// Configure is Expose that also plans which servers the harness starts with a
// session: a disabled one stays registered but is neither launched nor
// connected to, and an enabled one starts as usual. A server that start leaves
// out keeps its key. Plan.Servers reports each server that start names or that
// is hidden as a whole.
//
// Names of one server that ask for different states are an error. A Hide wins
// over Enabled. Reach is planned for a server that is off too, and
// counts once it is on again.
func Configure(surface session.Surface, exposure Exposure, start map[string]State, servers []Server) (Plan, error) {
	states, err := registeredStates(start, servers)
	if err != nil {
		return Plan{}, err
	}
	p, err := discover(surface, exposure, servers, toggles[surface.Harness()].hides)
	if err != nil {
		return Plan{}, err
	}
	named := slices.Collect(maps.Keys(start))
	hidden := map[string]bool{} // by registered name
	for _, r := range p.Results {
		if r.Effect != Hide || r.Server == "" || r.Tool != "" {
			continue
		}
		hidden[registered(servers, r.Server)] = r.Hidden
		if !slices.Contains(named, r.Server) {
			named = append(named, r.Server)
		}
	}
	off := map[string]bool{} // by registered name
	for _, server := range slices.Sorted(slices.Values(named)) {
		as := registered(servers, server)
		planned := p.start(as, states[as], hidden[as])
		planned.Server = server
		p.Servers = append(p.Servers, planned)
		off[as] = planned.LaunchPrevented || planned.EnablingUnhides
	}
	for i, r := range p.Results {
		if r.Effect == Reach && r.Mechanism != "" && off[registered(servers, r.Server)] {
			p.Results[i].Needs = append(r.Needs, "the server enabled again, which this plan turns off")
		}
	}
	return p.finish(), nil
}

// registeredStates returns the requested states by registered name.
func registeredStates(start map[string]State, servers []Server) (map[string]State, error) {
	states := map[string]State{}
	for _, server := range slices.Sorted(maps.Keys(start)) {
		as, state := registered(servers, server), start[server]
		// Another value, such as "disable", would otherwise enable the server.
		// Delete when State is no longer a string.
		if state != Enabled && state != Disabled {
			return nil, fmt.Errorf("%s: %q is neither enabled nor disabled", server, state)
		}
		// Two names of one server share its key, so the plan would promise what
		// it then overwrites. Delete when start takes only registered names.
		if other := states[as]; other != "" && other != state {
			return nil, fmt.Errorf("%s: start asks for the server registered as %s to be both %s and %s", server, as, other, state)
		}
		states[as] = state
	}
	return states, nil
}

// start answers for one server under its registered name.
func (p *planner) start(server string, state State, hidden bool) ServerPlan {
	key, support, app := toggles[p.harness], p.supports.Find("mcp_server", "start"), p.supports.Find("mcp_server", "switch")
	supported, held := p.supports.Supports("mcp_server", "start"), hidden && key.hides
	result := ServerPlan{Start: state, EnablingUnhides: held,
		Switch: Switch{app.Support, switchScopes[p.surface], app.VerifiedVersion, app.Note}}
	result.LaunchPrevented = supported && (state == Disabled || held)
	result.ToolsHidden = hidden || result.LaunchPrevented
	if support.Note != "" && (state != "" || result.LaunchPrevented) {
		result.Limits = []string{support.Note}
	}
	switch {
	case state == "" || !supported:
	case state == Enabled && held:
		result.Limits = append(result.Limits, "the same request hides the server, which turns it off")
	default:
		p.set(key.file, (state == Disabled) == key.off, append(slices.Clone(key.servers), server, key.key)...)
		result.Mechanism = key.key
		result.Needs = []string{"the server's connection in the same entry"}
	}
	return result
}

// Toggle is what the entry of a server says. It is what is saved, not whether
// the server runs.
type Toggle struct {
	State State  `json:"state"`
	Key   string `json:"key,omitempty"` // the key of the entry that decides
	// LaunchPrevented is false for a disabled server that the harness starts all
	// the same, and only hides the tools of.
	LaunchPrevented bool `json:"launch_prevented"`
}

// ReadToggle reads the entry of one server, as parsed from the file of a scope
// that Resolve locates, "user" or "project".
func ReadToggle(surface session.Surface, scope string, entry any) (Toggle, error) {
	supports, err := surface.Capabilities("")
	if err != nil {
		return Toggle{}, err
	}
	harness := surface.Harness()
	key, found := toggles[harness]
	if !found || !slices.ContainsFunc(host.Rows(bindingsTable), func(r []string) bool { return r[0] == scope+"_"+key.file && r[1] == harness }) {
		return Toggle{State: Unsupported}, nil
	}
	fields, _ := entry.(map[string]any)
	value, set := fields[key.key]
	flag, isBool := value.(bool)
	result := Toggle{State: Enabled, Key: key.key}
	switch {
	case fields == nil || set && !isBool:
		result.State = Invalid
	case !set:
		result.State = Unset
	case flag == key.off:
		result.State = Disabled
		result.LaunchPrevented = supports.Supports("mcp_server", "start")
	}
	return result, nil
}
