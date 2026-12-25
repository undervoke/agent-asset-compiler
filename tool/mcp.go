package tool

import (
	"cmp"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"regexp"
	"slices"
	"strings"
)

// mcpStyle is how a harness names the tool of an MCP server in a call.
type mcpStyle struct {
	prefix string
	join   string         // between server and tool; empty when the name leaves out the server
	other  *regexp.Regexp // characters replaced by _; * stays as a pattern
	// suffix ends the name of a tool that would share it with another tool, or
	// exceed max. Without one, both tools have the same name.
	suffix func(server, tool string) string
	max    int // 0 means no limit
}

var notWord = regexp.MustCompile(`[^A-Za-z0-9_*]`)

var mcpStyles = map[string]mcpStyle{
	"claude-code": {prefix: "mcp__", join: "__", other: regexp.MustCompile(`[^A-Za-z0-9_*-]`)},
	"codex": {prefix: "mcp__", join: "__", other: notWord,
		suffix: func(server, tool string) string { return digest(sha1.New(), 12, server, server, "", tool, tool) }},
	"pi": {prefix: "mcp__", join: "__", other: notWord, max: 64,
		suffix: func(server, tool string) string { return digest(sha256.New(), 8, server, tool) }},
	"opencode":    {join: "_", other: regexp.MustCompile(`[^A-Za-z0-9_*-]`)},
	"antigravity": {prefix: "mcp_", join: "_", other: regexp.MustCompile(`[^A-Za-z0-9_*-]`)},
	"cursor":      {prefix: "MCP:"},
	"grok":        {join: "__"}, // it skips a tool whose name would need more
	"hermes": {prefix: "mcp__", join: "__", other: notWord, max: 64,
		suffix: func(server, tool string) string {
			return digest(sha256.New(), 8, "mcp__"+notWord.ReplaceAllString(server, "_")+"__"+notWord.ReplaceAllString(tool, "_"))
		}},
}

func digest(h hash.Hash, length int, parts ...string) string {
	h.Write([]byte(strings.Join(parts, "\x00")))
	return "_" + hex.EncodeToString(h.Sum(nil))[:length]
}

func (s mcpStyle) clean(name string) string {
	if s.other == nil {
		return name
	}
	return s.other.ReplaceAllString(name, "_")
}

// head is what the names of a server's tools start with, before any is cut.
func (s mcpStyle) head(server string) string {
	if s.join == "" {
		return s.prefix
	}
	return s.prefix + s.clean(server) + s.join
}

// cut shortens a name so that a suffix still fits.
func (s mcpStyle) cut(name string) string {
	if s.max == 0 {
		return name
	}
	return name[:min(len(name), s.max-len(s.suffix("", "")))]
}

// names returns the names a tool can have in a call.
func (s mcpStyle) names(server, tool string) []string {
	plain := s.head(server) + s.clean(tool)
	if s.suffix == nil {
		return []string{plain}
	}
	suffixed := s.cut(plain) + s.suffix(server, tool)
	if s.max > 0 && len(plain) > s.max {
		return []string{suffixed}
	}
	return []string{plain, suffixed}
}

// wrapper is the tool through which Antigravity calls the tools of MCP servers
// that load lazily, which is the default.
const wrapper = "call_mcp_tool"

// identifyMCP returns the MCP tools a call may be, under registered names.
// Spelling cannot be reversed, so a tool is only recognized by a known name,
// which the servers and the rules supply.
func identifyMCP(harness string, call Call, servers []Server, rules []Rule) (targets []Target) {
	if harness == "antigravity" && call.Name == wrapper {
		return []Target{{Server: argument(call.Input, "ServerName"), Tool: argument(call.Input, "ToolName")}}
	}
	style := mcpStyles[harness]
	known := slices.Clone(servers)
	for _, r := range rules {
		if r.Server != "" {
			known = append(known, Server{Name: r.Server, Tools: []string{r.Tool}})
		}
	}
	for _, s := range known {
		for _, tool := range s.Tools {
			t := Target{Server: s.Name, Tool: tool}
			if tool != "" && slices.Contains(style.names(s.Name, tool), call.Name) && !slices.Contains(targets, t) {
				targets = append(targets, t)
			}
		}
	}
	recognized := len(targets) > 0
	for _, s := range known {
		if recognized && len(inventory(servers, s.Name)) > 0 || slices.ContainsFunc(targets, func(t Target) bool { return t.Server == s.Name }) {
			continue
		}
		// A tool nobody named keeps the spelling of the harness.
		if tool, ok := strings.CutPrefix(call.Name, style.cut(style.head(s.Name))); ok && tool != "" {
			targets = append(targets, Target{Server: s.Name, Tool: tool})
		}
	}
	name, ok := strings.CutPrefix(call.Name, style.prefix)
	server, tool, split := strings.Cut(name, "__")
	if ok && len(targets) == 0 && style.join == "__" && (split || style.prefix != "") {
		targets = append(targets, Target{Server: server, Tool: tool})
	}
	return targets
}

// registered returns the name the harness knows the server by.
func registered(servers []Server, server string) string {
	for _, s := range servers {
		if s.Name == server {
			return cmp.Or(s.As, s.Name)
		}
	}
	return server
}

// native describes the servers under their registered names, which the rules
// get too, so that both compare with what the harness reports.
func native(servers []Server, rules []Rule) ([]Server, []Rule) {
	servers, rules = slices.Clone(servers), slices.Clone(rules)
	for i, r := range rules {
		rules[i].Server = registered(servers, r.Server)
	}
	for i, s := range servers {
		servers[i] = Server{Name: cmp.Or(s.As, s.Name), Tools: s.Tools}
	}
	return servers, rules
}

// common returns the caller's name of a registered server.
func common(servers []Server, as string) string {
	for _, s := range servers {
		if cmp.Or(s.As, s.Name) == as {
			return s.Name
		}
	}
	return as
}

// inventory returns the described tools of a server by its registered name.
func inventory(servers []Server, server string) []string {
	for _, s := range servers {
		if cmp.Or(s.As, s.Name) == server {
			return s.Tools
		}
	}
	return nil
}
