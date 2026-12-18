// Package skill compiles a portable skill into documents relative to its skill directory.
package skill

import "strings"

// Source pairs a Markdown body with its build-time metadata. Callers read
// their own source files and construct it directly or decode it from JSON.
type Source struct {
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	InvocationName   string            `json:"invocation_name"`
	InvocationPolicy string            `json:"invocation_policy"`
	Body             string            `json:"body"`
	Invokes          map[string]string `json:"invokes"` // skill ID -> invocation name
	Resources        []Resource        `json:"resources"`
	ResourceBinding  string            `json:"resource_binding"` // caller lines appended to the Resource Binding section
	MCP              map[string]Server `json:"mcp"`              // declared servers for {MCP_CALL} and the mcp_dependencies contract
	OS               string            `json:"os"`               // GOOS of the install machine; only "windows" changes output
	Claude           ClaudeOptions     `json:"claude"`
	Codex            CodexOptions      `json:"codex"`
}

// Resource is a companion file the caller ships relative to SKILL.md.
type Resource struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Executable bool   `json:"executable"`
	Binary     bool   `json:"binary"` // a native executable, which Windows names with .exe
}

// path is where the resource lives for goos. The Markdown binding and the
// layout both use it so references match installed names.
func (r Resource) path(goos string) string {
	if r.Binary && goos == "windows" && !strings.HasSuffix(strings.ToLower(r.Path), ".exe") {
		return r.Path + ".exe"
	}
	return r.Path
}

// Server maps each logical tool to its call name per target.
type Server struct {
	Description string                       `json:"description"`
	Tools       map[string]map[string]string `json:"tools"`
}

type ClaudeOptions struct {
	WhenToUse       string   `json:"when_to_use"`
	ArgumentHint    string   `json:"argument_hint"`
	Arguments       []string `json:"arguments"`
	UserInvocable   *bool    `json:"user_invocable"`
	DisallowedTools []string `json:"disallowed_tools"`
}

type CodexOptions struct {
	ShortDescription string `json:"short_description"`
	DefaultPrompt    string `json:"default_prompt"`
}
