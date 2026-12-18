package skill

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

const (
	ExplicitOnly  = "explicit-only"
	ModelEligible = "model-eligible"
)

const explicitOnly = "Invoke this Skill only for a new explicit user request."

const skillPath, openAIPath = "SKILL.md", "agents/openai.yaml"

// Result separates the generated preamble from the resolved body so a caller
// can wrap the body in its own source markers.
type Result struct {
	Preamble  string
	Body      string
	OpenAI    string
	resources map[string]File
}

// File is one entry of the skill directory. A generated document carries
// Content; a resource entry names the Resource whose bytes the caller supplies.
type File struct {
	Content    string `json:"content,omitempty"`
	Resource   string `json:"resource,omitempty"`
	Executable bool   `json:"executable,omitempty"`
}

// Files returns the skill directory keyed by slash-separated relative path.
func (r Result) Files() map[string]File {
	files := map[string]File{skillPath: {Content: r.Preamble + r.Body}}
	if r.OpenAI != "" {
		files[openAIPath] = File{Content: r.OpenAI}
	}
	maps.Copy(files, r.resources)
	return files
}

// Compile resolves one target without reading files or installed state.
func Compile(target string, src Source) (Result, error) {
	h, ok := harnesses[target]
	if !ok {
		return Result{}, fmt.Errorf("unknown target %q", target)
	}
	if err := src.validate(); err != nil {
		return Result{}, err
	}
	body, err := src.bind(h)
	if err != nil {
		return Result{}, err
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	name, err := h.name("skill_name", src.Name, src.InvocationName)
	if err != nil {
		return Result{}, err
	}
	invocations, err := h.invocations(src.Invokes)
	if err != nil {
		return Result{}, err
	}
	inputs := src.inputs()
	header := fmt.Sprintf("---\nname: %s\ndescription: %s\n%s---\n\n", yamlName(name), strconv.Quote(src.Description), h.fields("frontmatter", inputs))
	if src.InvocationPolicy == ExplicitOnly && h.supports["invocation_policy"] {
		header += explicitOnly + "\n\n"
	}
	result := Result{Preamble: header + invocations + src.resources(), Body: body, OpenAI: h.fields("openai", inputs)}
	generated := []string{skillPath}
	if result.OpenAI != "" {
		generated = append(generated, openAIPath)
	}
	if result.resources, err = src.layout(generated); err != nil {
		return Result{}, err
	}
	return result, nil
}

// layout keys each resource by its installed path beside the generated paths.
// Two entries at one path, or a file where another entry needs a directory,
// cannot both be written: resource bytes would replace SKILL.md, or a resource
// file "agents" would leave Codex without agents/openai.yaml in a partial
// install. Delete the checks when Files no longer keys by path.
func (s Source) layout(generated []string) (map[string]File, error) {
	files := map[string]File{}
	for _, p := range generated {
		files[p] = File{}
	}
	for _, r := range s.Resources {
		p := r.path(s.OS)
		if _, taken := files[p]; taken {
			return nil, fmt.Errorf("resource %q path %q is already in the skill directory", r.ID, p)
		}
		files[p] = File{Resource: r.ID, Executable: r.Executable || r.Binary}
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if dir := fileAncestor(files, p); dir != "" {
			return nil, fmt.Errorf("path %q needs %q to be a directory, not a file", p, dir)
		}
	}
	for _, p := range generated {
		delete(files, p)
	}
	return files, nil
}

// fileAncestor returns the nearest directory of p that files holds as a file.
func fileAncestor(files map[string]File, p string) string {
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		if _, file := files[dir]; file {
			return dir
		}
	}
	return ""
}

func (s Source) validate() error {
	for _, required := range []string{s.Name, s.Description, s.Body} {
		if strings.TrimSpace(required) == "" {
			return fmt.Errorf("name, description and body are required")
		}
	}
	for _, r := range s.Resources {
		// Paths are slash-separated and stay inside the skill directory on every OS.
		if r.ID == "" || r.Path == "." || !fs.ValidPath(r.Path) || strings.ContainsAny(r.Path, `\:`) {
			return fmt.Errorf("resource %q needs an id and a relative path inside the skill directory, got %q", r.ID, r.Path)
		}
	}
	switch s.InvocationPolicy {
	case "", ExplicitOnly, ModelEligible:
		return nil
	default:
		return fmt.Errorf("unknown invocation policy %q", s.InvocationPolicy)
	}
}

// yamlName writes ordinary names plain, as devtune does, and quotes any name
// YAML would read as another type or as a mapping.
func yamlName(name string) string {
	plain := name[0] >= 'a' && name[0] <= 'z' || name[0] >= 'A' && name[0] <= 'Z'
	for _, r := range name {
		plain = plain && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(":._-", r))
	}
	switch strings.ToLower(name) {
	case "true", "false", "yes", "no", "on", "off", "y", "n", "null":
		plain = false
	}
	if plain && !strings.HasSuffix(name, ":") {
		return name
	}
	return strconv.Quote(name)
}

// bind resolves host tool and MCP placeholders.
func (s Source) bind(h *harness) (string, error) {
	body := s.Body
	if strings.Contains(body, "{ASK_TOOL}") {
		ask, ok := h.value("ask_tool", "text")
		if !ok {
			return "", fmt.Errorf("%s has no binding for {ASK_TOOL}", h.target)
		}
		body = strings.ReplaceAll(body, "{ASK_TOOL}", ask)
	}
	_, direct := h.value("mcp_call", "direct")
	proxy, proxied := h.value("mcp_call", "proxy")
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(body, "{MCP_CALL:")
		b.WriteString(before)
		if !found {
			return b.String(), nil
		}
		ref, after, closed := strings.Cut(rest, "}")
		if !closed {
			return "", fmt.Errorf("unterminated {MCP_CALL: placeholder")
		}
		server, tool, _ := strings.Cut(ref, "/")
		call := s.MCP[server].Tools[tool][h.target]
		if call == "" || !direct && !proxied {
			return "", fmt.Errorf("%s has no binding for {MCP_CALL:%s}", h.target, ref)
		}
		if proxied {
			call = fmt.Sprintf("%s({ tool: %q, args: {...} })", proxy, call)
		}
		b.WriteString(call)
		body = after
	}
}

// inputs maps each contract that reads a source field to its value.
func (s Source) inputs() map[string]any {
	return map[string]any{
		"when_to_use":       s.Claude.WhenToUse,
		"argument_hint":     s.Claude.ArgumentHint,
		"arguments":         s.Claude.Arguments,
		"display_name":      cmp.Or(s.InvocationName, s.Name),
		"short_description": s.Codex.ShortDescription,
		"default_prompt":    s.Codex.DefaultPrompt,
		"mcp_dependencies":  s.MCP,
		"invocation_policy": s.InvocationPolicy,
		"user_invocable":    s.Claude.UserInvocable,
		"disallowed_tools":  s.Claude.DisallowedTools,
	}
}

// fields writes inputs through the target's bindings of kind. A dotted key
// nests under its section; sections and the keys in each keep the order rows
// first write them, and the first row to write a key wins.
func (h *harness) fields(kind string, inputs map[string]any) string {
	var sections []string // "" holds top-level keys
	groups, written := map[string]string{}, map[string]bool{}
	for _, r := range h.bindings {
		if r.kind != kind || written[r.key] {
			continue
		}
		indent, section, leaf := "", "", r.key
		if parent, child, nested := strings.Cut(r.key, "."); nested {
			indent, section, leaf = "  ", parent, child
		}
		value := r.render(inputs[r.contract], indent)
		if value == "" {
			continue
		}
		if _, seen := groups[section]; !seen {
			sections = append(sections, section)
		}
		written[r.key] = true
		groups[section] += indent + leaf + ":" + value
	}
	var b strings.Builder
	for _, section := range sections {
		if section != "" {
			b.WriteString(section + ":\n")
		}
		b.WriteString(groups[section])
	}
	return b.String()
}

// render formats what follows "key:" in YAML, or "" when the row writes
// nothing. A row with an input writes its value when the source matches it.
func (r binding) render(input any, indent string) string {
	if r.input != "" {
		if input != r.input {
			return ""
		}
		return " " + r.value + "\n"
	}
	var items strings.Builder
	switch v := input.(type) {
	case string:
		if v != "" {
			return " " + strconv.Quote(v) + "\n"
		}
	case *bool:
		if v != nil {
			return fmt.Sprintf(" %t\n", *v)
		}
	case []string:
		for _, item := range v {
			fmt.Fprintf(&items, "%s  - %s\n", indent, strconv.Quote(item))
		}
	case map[string]Server:
		for _, server := range slices.Sorted(maps.Keys(v)) {
			fmt.Fprintf(&items, "%s  - type: \"mcp\"\n%s    value: %s\n%s    description: %s\n",
				indent, indent, strconv.Quote(server), indent, strconv.Quote(v[server].Description))
		}
	}
	if items.Len() == 0 {
		return ""
	}
	return "\n" + items.String()
}

func (h *harness) invocations(peers map[string]string) (string, error) {
	if len(peers) == 0 {
		return "", nil
	}
	prefix, _ := h.value("peer_invocation", "prefix")
	var b strings.Builder
	b.WriteString("## Invocation Binding\n\n")
	for _, id := range slices.Sorted(maps.Keys(peers)) {
		peer, err := h.name("peer_invocation", id, peers[id])
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "- `%s`: invoke `%s%s`.\n", id, prefix, peer)
	}
	b.WriteByte('\n')
	return b.String(), nil
}

func (s Source) resources() string {
	if len(s.Resources) == 0 && s.ResourceBinding == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Resource Binding\n\n")
	for _, r := range s.Resources {
		fmt.Fprintf(&b, "Resolve `%s` relative to this `SKILL.md` at `%s`", r.ID, r.path(s.OS))
		if r.Executable || r.Binary {
			b.WriteString(", convert it to an absolute path, and invoke that exact file.\n")
		} else {
			b.WriteString(" and read it only when the shared body directs you to it.\n")
		}
	}
	if s.ResourceBinding != "" {
		b.WriteString(strings.TrimSuffix(s.ResourceBinding, "\n") + "\n")
	}
	b.WriteByte('\n')
	return b.String()
}
