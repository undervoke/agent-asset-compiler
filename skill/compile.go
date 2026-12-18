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
	d, ok := targets[target]
	if !ok {
		return Result{}, fmt.Errorf("unknown target %q", target)
	}
	if err := src.validate(); err != nil {
		return Result{}, err
	}
	body, err := src.bind(target, d)
	if err != nil {
		return Result{}, err
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	header := src.frontMatter(target, d)
	if src.InvocationPolicy == ExplicitOnly {
		header += explicitOnly + "\n\n"
	}
	result := Result{Preamble: header + d.invocations(src.Invokes) + src.resources(), Body: body}
	generated := []string{skillPath}
	if target == "codex" {
		result.OpenAI = src.openAI()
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
func (s Source) bind(target string, d dialect) (string, error) {
	body := s.Body
	if strings.Contains(body, "{ASK_TOOL}") {
		if d.ask == "" {
			return "", fmt.Errorf("%s has no binding for {ASK_TOOL}", target)
		}
		body = strings.ReplaceAll(body, "{ASK_TOOL}", d.ask)
	}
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
		call := s.MCP[server].Tools[tool][target]
		if call == "" {
			return "", fmt.Errorf("%s has no binding for {MCP_CALL:%s}", target, ref)
		}
		if d.proxy != "" {
			call = fmt.Sprintf("%s({ tool: %q, args: {...} })", d.proxy, call)
		}
		b.WriteString(call)
		body = after
	}
}

func (s Source) frontMatter(target string, d dialect) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nname: %s\ndescription: %s\n", yamlName(d.name(s.Name, s.InvocationName)), strconv.Quote(s.Description))
	claude := target == "claude-code"
	if claude {
		writeString(&b, "when_to_use", s.Claude.WhenToUse)
		writeString(&b, "argument-hint", s.Claude.ArgumentHint)
		writeList(&b, "arguments", s.Claude.Arguments)
	}
	if target != "codex" && s.InvocationPolicy != "" {
		fmt.Fprintf(&b, "disable-model-invocation: %t\n", s.InvocationPolicy == ExplicitOnly)
	}
	if claude {
		if s.InvocationPolicy == ExplicitOnly {
			b.WriteString("user-invocable: true\n")
		} else if s.Claude.UserInvocable != nil {
			fmt.Fprintf(&b, "user-invocable: %t\n", *s.Claude.UserInvocable)
		}
		writeList(&b, "disallowed-tools", s.Claude.DisallowedTools)
	}
	b.WriteString("---\n\n")
	return b.String()
}

func writeString(b *strings.Builder, key, value string) {
	if value != "" {
		fmt.Fprintf(b, "%s: %s\n", key, strconv.Quote(value))
	}
}

func writeList(b *strings.Builder, key string, values []string) {
	if len(values) == 0 {
		return
	}
	b.WriteString(key + ":\n")
	for _, value := range values {
		fmt.Fprintf(b, "  - %s\n", strconv.Quote(value))
	}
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

func (s Source) openAI() string {
	var b strings.Builder
	fmt.Fprintf(&b, "interface:\n  display_name: %s\n", strconv.Quote(cmp.Or(s.InvocationName, s.Name)))
	if s.Codex.ShortDescription != "" {
		fmt.Fprintf(&b, "  short_description: %s\n", strconv.Quote(s.Codex.ShortDescription))
	}
	if s.Codex.DefaultPrompt != "" {
		fmt.Fprintf(&b, "  default_prompt: %s\n", strconv.Quote(s.Codex.DefaultPrompt))
	}
	if len(s.MCP) != 0 {
		b.WriteString("dependencies:\n  tools:\n")
		for _, server := range slices.Sorted(maps.Keys(s.MCP)) {
			fmt.Fprintf(&b, "    - type: \"mcp\"\n      value: %s\n      description: %s\n",
				strconv.Quote(server), strconv.Quote(s.MCP[server].Description))
		}
	}
	if s.InvocationPolicy != "" {
		fmt.Fprintf(&b, "policy:\n  allow_implicit_invocation: %t\n", s.InvocationPolicy == ModelEligible)
	}
	return b.String()
}
