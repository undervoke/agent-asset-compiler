package skill

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// dialect holds one host's conventions. The name in front matter and the
// name used to invoke a peer can differ.
type dialect struct {
	ask    string
	proxy  string // MCP calls go through this tool instead of direct names
	prefix string
	name   func(id, alias string) string
	peer   func(id, alias string) string
	// User skills live in override/skills when the host's variable is set,
	// else in Home/home/skills. Project skills live in Project/project.
	home, skills, project string
	override              func(Roots) string
}

func byID(id, _ string) string        { return id }
func byAlias(id, alias string) string { return cmp.Or(alias, id) }
func hyphenated(id, alias string) string {
	return strings.ReplaceAll(byAlias(id, alias), ":", "-")
}

var targets = map[string]dialect{
	"claude-code": {ask: "AskUserQuestion", prefix: "/", name: byAlias, peer: byAlias,
		home: ".claude", skills: "skills", project: ".claude/skills"},
	"opencode": {ask: "question", prefix: "@", name: byAlias, peer: byID,
		home: ".config", skills: "opencode/skills", project: ".opencode/skills", override: func(r Roots) string { return r.XDGConfigHome }},
	"codex": {ask: "request_user_input or request_user_input_async", prefix: "$", name: byID, peer: byAlias,
		home: ".codex", skills: "skills", project: ".codex/skills", override: func(r Roots) string { return r.CodexHome }},
	"pi": {ask: "ask_user_question", proxy: "mcp", prefix: "/skill:", name: hyphenated, peer: hyphenated,
		home: ".pi/agent", skills: "skills", project: ".pi/skills", override: func(r Roots) string { return r.PiCodingAgentDir }},
	"antigravity": {ask: "ask_question", prefix: "/", name: byID, peer: byID,
		home: ".gemini", skills: "config/skills", project: ".agents/skills"},
	"cursor": {prefix: "/", name: byID, peer: byAlias,
		home: ".cursor", skills: "skills"},
}

func (d dialect) invocations(peers map[string]string) string {
	if len(peers) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Invocation Binding\n\n")
	for _, id := range slices.Sorted(maps.Keys(peers)) {
		fmt.Fprintf(&b, "- `%s`: invoke `%s%s`.\n", id, d.prefix, d.peer(id, peers[id]))
	}
	b.WriteByte('\n')
	return b.String()
}
