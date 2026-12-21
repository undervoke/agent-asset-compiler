// Package tool names built-in, MCP and shell tools the same way on every
// harness, and converts what a caller wants hidden, shown, allowed, asked
// about or denied into the settings, launch options and hook rules of one.
package tool

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"slices"

	"github.com/undervoke/agent-protocol-kit/internal/host"
	"github.com/undervoke/agent-protocol-kit/session"
)

// Target is a built-in tool or the tools of an MCP server.
type Target struct {
	// Builtin is a common name of names.tsv, such as "shell" or "web_search",
	// or Rest in a rule of Permit.
	Builtin string `json:"builtin,omitempty"`
	// Command narrows "shell" to commands. In a rule it is a pattern for one
	// simple command: * matches any text, and a final " *" that is the only one
	// also matches the command without arguments. In a call it is the line.
	Command string `json:"command,omitempty"`

	Server string `json:"server,omitempty"` // Server.Name of an MCP server
	Tool   string `json:"tool,omitempty"`   // empty means every tool of Server
}

// Rest is the Target.Builtin of a rule for the calls no other rule covers.
const Rest = "*"

func (t Target) String() string {
	switch {
	case t.Command != "":
		return t.Builtin + "(" + t.Command + ")"
	case t.Server != "":
		return t.Server + "/" + cmp.Or(t.Tool, "*")
	}
	return t.Builtin
}

// Server describes an MCP server. Targets can also name a server that is not
// described, under the name it is registered with, but only described ones show
// that a harness gives tools of two servers one name.
type Server struct {
	Name string `json:"name"`
	// As is the name the harness registers it under, when that differs.
	As string `json:"as,omitempty"`
	// Tools lists what the server offers. A harness that can only hide tools
	// one by one needs it to show just a few.
	Tools []string `json:"tools,omitempty"`
}

// Call is a tool call as a hook or an event stream reports it.
type Call struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input,omitempty"`
}

//go:embed names.tsv
var namesTable string

type name struct{ builtin, harness, call, setting string }

var names = func() (list []name) {
	for _, r := range host.Rows(namesTable) {
		list = append(list, name{r[0], r[1], r[2], r[3]})
	}
	return list
}()

// Names returns the names under which calls to the target reach a hook on the
// surface. It is empty when the surface has no such tool, or when naming every
// tool of a server needs Server.Tools.
func Names(surface session.Surface, target Target, servers []Server) (list []string) {
	harness := surface.Harness()
	if target.Server == "" {
		for _, n := range names {
			if n.harness == harness && n.builtin == target.Builtin && !slices.Contains(list, n.call) {
				list = append(list, n.call)
			}
		}
		return list
	}
	server, tools := registered(servers, target.Server), []string{target.Tool}
	if target.Tool == "" {
		tools = inventory(servers, server)
	}
	for _, tool := range tools {
		list = append(list, mcpStyles[harness].names(server, tool)...)
	}
	if harness == "antigravity" {
		list = append(list, wrapper)
	}
	return list
}

// Identify returns the targets a call may be. Several mean the harness gives
// them one name: Codex edits and writes with one tool, and names such as a_b_c
// do not tell where the server ends. None means the tool is unknown here. A
// server or tool that servers do not describe appears as the harness spells it.
func Identify(surface session.Surface, call Call, servers []Server) []Target {
	described, _ := native(servers, nil)
	targets := identify(surface.Harness(), call, described, nil)
	for i, t := range targets {
		targets[i].Server = common(servers, t.Server)
	}
	return targets
}

// identify is Identify under registered names. Rules name tools the servers may
// not describe.
func identify(harness string, call Call, servers []Server, rules []Rule) (targets []Target) {
	for _, n := range names {
		if n.harness != harness || n.call != call.Name {
			continue
		}
		target := Target{Builtin: n.builtin}
		if n.builtin == "shell" {
			target.Command = commandLine(harness, call.Input)
		}
		targets = append(targets, target)
	}
	if len(targets) > 0 {
		return targets
	}
	return identifyMCP(harness, call, servers, rules)
}

// commandKeys are where the harnesses put the shell line, when not in "command"
// alone.
var commandKeys = map[string][]string{"antigravity": {"CommandLine"}, "codex": {"command", "cmd"}}

// commandLine reads the shell line that a harness runs.
func commandLine(harness string, input json.RawMessage) string {
	keys := commandKeys[harness]
	if keys == nil {
		keys = []string{"command"}
	}
	for _, key := range keys {
		if line := argument(input, key); line != "" {
			return line
		}
	}
	return ""
}

// argument reads one argument of a call by its exact name. A struct would also
// take "Command" for "command", which Pi ignores, and so let an agent show one
// line to a rule and run another.
func argument(input json.RawMessage, name string) (value string) {
	var arguments map[string]json.RawMessage
	json.Unmarshal(input, &arguments)
	json.Unmarshal(arguments[name], &value)
	return value
}
