package tool

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/undervoke/agent-protocol-kit/internal/host"
)

// Path is a way the model gets to an MCP tool.
type Path string

const (
	// Declared puts the definition of the tool in every request.
	Declared Path = "declared"
	// Searched leaves the definition for the model to look up.
	Searched Path = "searched"
	// Scripted lets a program of the model call the tool: codemode of Pi,
	// execute of OpenCode, and exec of Codex.
	Scripted Path = "scripted"
)

// Access asks to leave only these paths to the tools of a server open.
type Access struct {
	Target
	Paths []Path `json:"paths"`
}

// Reached are the paths that stay open under a condition.
type Reached struct {
	// When lists the values that lead to these paths, as in Resolution.
	When map[string][]string `json:"when,omitempty"`
	// Paths is empty when the model does not find the tool, and nil when Needs
	// tells what they depend on.
	Paths []Path `json:"paths"`
	// VerifiedVersion is the version the paths were tried on. It is empty for
	// what only the documentation of the harness says.
	VerifiedVersion string `json:"verified_version,omitempty"`
	// Needs tells what the paths depend on when the condition leaves it out.
	Needs []string `json:"needs,omitempty"`
	Note  string   `json:"note,omitempty"`
}

// Through returns the paths that stay open under the condition a caller
// launches with. With Needs they are unknown. access.tsv has the names:
// tool_search and codemode tell whether something else gives the session that
// tool, such as ENABLE_TOOL_SEARCH and --tools for Claude Code, the model for
// Codex Desktop, or another server for Pi. execute is the permission of that
// tool in OpenCode, and tool_mode is that of the model in Codex Desktop, or
// direct where the model has none and the feature code_mode is off. model.List
// reports both names for a model of Codex Desktop.
func (r Result) Through(condition Condition) Reached {
	fits, needs := settle(r.Reached, condition, func(r Reached) map[string][]string { return r.When },
		func(a, b Reached) bool { return slices.Equal(a.Paths, b.Paths) })
	if needs != nil {
		return Reached{Needs: needs}
	}
	return fits[0]
}

//go:embed access.tsv
var accessTable string

// way is a value of the setting that a harness has for paths.
type way struct {
	setting string
	reached []Reached
}

// ways returns the values a harness has, in the order of the table.
func ways(harness string) (list []way) {
	for _, r := range host.Rows(accessTable) {
		if r[0] != harness {
			continue
		}
		if len(list) == 0 || list[len(list)-1].setting != r[1] {
			list = append(list, way{setting: r[1]})
		}
		row := Reached{When: whenOf(r[2]), Paths: []Path{}, VerifiedVersion: r[4], Note: r[5]}
		for _, path := range strings.Split(r[3], ",") {
			if path != "none" {
				row.Paths = append(row.Paths, Path(path))
			}
		}
		last := &list[len(list)-1]
		last.reached = append(last.reached, row)
	}
	return list
}

// accessSettings write a value for a whole server, for one tool, or for either.
var accessSettings = map[string]struct {
	name         string
	server, tool bool
	write        func(p *planner, t Target, setting string)
}{
	"claude-code": {"alwaysLoad", true, false, func(p *planner, t Target, setting string) {
		p.set("mcp", setting == "true", "mcpServers", t.Server, "alwaysLoad")
	}},
	"opencode": {"codemode", true, false, func(p *planner, t Target, setting string) {
		p.set("settings", setting == "true", "mcp", "servers", t.Server, "codemode")
	}},
	"codex": {"omit_tools_from", true, false, func(p *planner, t Target, setting string) {
		// An entry that is there already would close a path of the request.
		omitted := strings.FieldsFunc(setting, func(c rune) bool { return c == ',' })
		p.Settings = append(p.Settings, Setting{File: "settings", Key: []string{"mcp_servers", t.Server, "omit_tools_from"}, Value: omitted, Replace: true})
	}},
	"pi": {"exposure", true, true, func(p *planner, t Target, setting string) {
		if t.Tool == "" {
			p.set("mcp", setting, "mcpServers", t.Server, "exposure")
			return
		}
		p.set("mcp", setting, "mcpServers", t.Server, "toolExposure", t.Tool)
	}},
	"antigravity": {"eager", false, true, func(p *planner, t Target, setting string) {
		p.set("mcp", setting == "true", "mcpServers", t.Server, "tools", t.Tool, "eager")
	}},
}

// byName tells what a call that takes none of the paths comes to.
var byName = map[string]string{
	"claude-code": "a call that names the tool runs without a search too",
	"opencode":    "a call that names the tool runs outside execute too",
	"codex":       "a call that names the tool runs whatever its paths are",
	"antigravity": "call_mcp_tool, which is there while another MCP tool is not declared, runs a declared one too",
}

func (p *planner) reachAll(requests []Access, servers []Server) {
	for _, access := range requests {
		access.Server = registered(servers, access.Server)
		p.reaches = append(p.reaches, access.Target)
	}
	for i, access := range requests {
		p.add(Rule{Target: access.Target, Effect: Reach}, p.reach(Access{p.reaches[i], access.Paths}))
	}
}

// reach answers one request, which names its server as registered. Of two for
// the same target the first one counts.
func (p *planner) reach(access Access) Result {
	setting := accessSettings[p.harness]
	t := access.Target
	var limit string
	switch chosen, found := choose(ways(p.harness), access.Paths); {
	case setting.write == nil:
		limit = fmt.Sprintf("%s has no setting for how the model gets to a tool", p.surface)
	case t.Server == "":
		limit = "only the tools of an MCP server have paths to choose from"
	case len(access.Paths) == 0:
		limit = "without a path the model could not find the tool, which is what Hide asks for"
	case p.closed(t):
		limit = "the same request hides it"
	case t.Tool != "" && p.narrowed(t.Server) != nil && !slices.Contains(p.shown, t):
		limit = "the same request shows only other tools of this server"
	case slices.Contains(p.opened, t):
		limit = "an earlier one of the same request sets its paths"
	case !found:
		limit = fmt.Sprintf("%s offers none of these paths", p.surface)
	case t.Tool != "" && !setting.tool:
		limit = fmt.Sprintf("%s sets %s for a whole server", p.surface, setting.name)
	case t.Tool == "" && !setting.server && len(p.tools(t)) == 0:
		limit = fmt.Sprintf("%s sets %s for each tool, which needs Server.Tools", p.surface, setting.name)
	default:
		return p.reached(t, access.Paths, chosen)
	}
	return Result{Limits: []string{limit}}
}

// closed reports whether a Hide leaves the paths to a target without use, also
// after the server is enabled again.
func (p *planner) closed(t Target) bool {
	return slices.ContainsFunc(p.rules, func(r Rule) bool {
		return r.Effect == Hide && r.covers(t) && !(p.revives && r.Tool == "")
	})
}

// narrowed returns the tools a server shows where it shows no other.
func (p *planner) narrowed(server string) (list []Target) {
	for _, t := range p.shown {
		if t.Server == server {
			list = append(list, t)
		}
	}
	return list
}

// choose returns the setting that comes closest to the requested paths over the
// launches it is known for: first by how many of them it opens, then by how few
// others. Of equals the last one leaves the most to the harness.
func choose(list []way, paths []Path) (best way, found bool) {
	top := 0.0
	for _, w := range list {
		wanted, others := 0, 0
		for _, r := range w.reached {
			extra := len(r.beyond(paths))
			wanted, others = wanted+len(r.Paths)-extra, others+extra
		}
		if score := float64(10*wanted-others) / float64(len(w.reached)); wanted > 0 && score >= top {
			best, found, top = w, true, score
		}
	}
	return best, found
}

// beyond returns the paths that stay open without being requested.
func (r Reached) beyond(paths []Path) []Path {
	return slices.DeleteFunc(slices.Clone(r.Paths), func(path Path) bool { return slices.Contains(paths, path) })
}

// reached applies a setting and reports what it leaves open.
func (p *planner) reached(t Target, paths []Path, w way) Result {
	setting := accessSettings[p.harness]
	p.opened = append(p.opened, t)
	targets := []Target{t}
	if shown := p.narrowed(t.Server); setting.tool && t.Tool == "" && shown != nil {
		targets = shown // what a server says about each of them counts more
	} else if !setting.server {
		targets = p.tools(t)
	}
	// What a request says about one tool counts more than what it says about
	// the server.
	own := slices.DeleteFunc(slices.Clone(p.reaches), func(other Target) bool { return t.Tool != "" || other.Server != t.Server || other.Tool == "" })
	for _, target := range targets {
		if !slices.Contains(own, target) && !p.closed(target) {
			setting.write(p, target, w.setting)
		}
	}
	result := Result{Mechanism: setting.name, Reached: w.reached, Needs: []string{"the server's connection in the same entry"}}
	if p.harness == "claude-code" && w.setting == "false" {
		result.Needs = append(result.Needs, "Claude Code 2.1.287 or later")
	}
	result.Limits = p.open(t, paths, w)
	if setting.tool {
		for _, other := range own {
			result.Limits = append(result.Limits, fmt.Sprintf("the same request names %s by itself", other))
		}
	}
	return result
}

// open tells what a setting leaves open beyond the requested paths.
func (p *planner) open(t Target, paths []Path, w way) (limits []string) {
	if p.harness == "pi" && t.Tool == "" && p.narrowed(t.Server) == nil {
		limits = append(limits, "an entry of toolExposure that is there already counts more for its tools")
	}
	for _, r := range w.reached {
		if len(r.Paths) == 0 {
			limits = append(limits, "the model does not find the tool"+during(r.When))
		}
		for _, path := range r.beyond(paths) {
			limits = append(limits, fmt.Sprintf("%s stays open%s; only a denial by Permit blocks the calls", path, during(r.When)))
		}
	}
	if limit := byName[p.harness]; limit != "" {
		limits = append(limits, limit)
	}
	if p.harness == "codex" {
		limits = append(limits, bundledOnly)
	}
	if !accessSettings[p.harness].server && t.Tool == "" {
		limits = append(limits, "tools the server adds later keep their paths")
	}
	return limits
}

// during names a condition in a sentence.
func during(when map[string][]string) string {
	if len(when) == 0 {
		return ""
	}
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(when)) {
		parts = append(parts, name+"="+strings.Join(when[name], " or "))
	}
	return " with " + strings.Join(parts, " and ")
}
